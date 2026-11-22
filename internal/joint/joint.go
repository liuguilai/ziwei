package joint

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/liuguilai/ziwei/internal/db"
	"github.com/liuguilai/ziwei/internal/version"
)

var (
	ErrState = errors.New("joint state")
	ErrLimit = errors.New("joint limit")
)

type Service struct{ DB *db.DB }

type Workspace struct {
	ID             string `json:"id"`
	Epoch          int    `json:"epoch"`
	State          string `json:"state"`
	FreePointsUsed int    `json:"free_points_used"`
	DeepRounds     int    `json:"deep_rounds"`
	InviteToken    string `json:"invite_token,omitempty"`
}

func (s *Service) Open(ctx context.Context, buyerID, entID string) (Workspace, error) {
	id := uuid.NewString()
	token, err := token()
	if err != nil {
		return Workspace{}, err
	}
	exp := time.Now().UTC().Add(14 * 24 * time.Hour).Format(time.RFC3339Nano)
	err = s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		now := db.Now()
		if _, err := tx.ExecContext(ctx, `
INSERT INTO joint_workspaces(id, buyer_user_id, entitlement_id, epoch, state, free_points_used, deep_rounds, created_at)
VALUES(?, ?, ?, 1, 'pending', 0, 0, ?)`, id, buyerID, entID, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO joint_members(workspace_id, user_id, role, consented_at) VALUES(?, ?, 'buyer', ?)`, id, buyerID, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO joint_invites(token, workspace_id, epoch, expires_at) VALUES(?, ?, 1, ?)`, token, id, exp); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO audit_log(id, actor_id, action, entity, entity_id, detail, created_at) VALUES(?, ?, 'joint.open', 'workspace', ?, '', ?)`,
			uuid.NewString(), buyerID, id, now)
		return err
	})
	if err != nil {
		return Workspace{}, err
	}
	return Workspace{ID: id, Epoch: 1, State: "pending", InviteToken: token}, nil
}

func (s *Service) Accept(ctx context.Context, invite, userID, chartID string) error {
	return s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		var ws, exp string
		var epoch int
		var accepted sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT workspace_id, epoch, expires_at, accepted_by FROM joint_invites WHERE token = ?`, invite).Scan(&ws, &epoch, &exp, &accepted)
		if err != nil {
			return err
		}
		t, err := time.Parse(time.RFC3339Nano, exp)
		if err != nil || time.Now().After(t) {
			return fmt.Errorf("invite expired")
		}
		var current int
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT epoch, state FROM joint_workspaces WHERE id = ?`, ws).Scan(&current, &state); err != nil {
			return err
		}
		if current != epoch || state == "revoked" {
			return ErrState
		}
		now := db.Now()
		if _, err := tx.ExecContext(ctx, `
INSERT INTO joint_members(workspace_id, user_id, chart_id, role, consented_at) VALUES(?, ?, ?, 'guest', ?)
ON CONFLICT(workspace_id, user_id) DO UPDATE SET chart_id = excluded.chart_id, consented_at = excluded.consented_at`,
			ws, userID, chartID, now); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE joint_workspaces SET state = 'active' WHERE id = ?`, ws)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE joint_invites SET accepted_by = ? WHERE token = ?`, userID, invite)
		return err
	})
}

func (s *Service) FreePoint(ctx context.Context, userID, wsID, body string) error {
	return s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		if err := member(ctx, tx, wsID, userID); err != nil {
			return err
		}
		var used, epoch int
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT free_points_used, epoch, state FROM joint_workspaces WHERE id = ?`, wsID).Scan(&used, &epoch, &state); err != nil {
			return err
		}
		if state != "active" {
			return ErrState
		}
		if used >= version.FreeJointPoints {
			return ErrLimit
		}
		res, err := tx.ExecContext(ctx, `UPDATE joint_workspaces SET free_points_used = free_points_used + 1 WHERE id = ? AND free_points_used < ?`, wsID, version.FreeJointPoints)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return ErrLimit
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO joint_points(id, workspace_id, epoch, kind, body, created_at) VALUES(?, ?, ?, 'free', ?, ?)`,
			uuid.NewString(), wsID, epoch, body, db.Now())
		return err
	})
}

func (s *Service) RecordDeep(ctx context.Context, userID, wsID, body string) error {
	return s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		if err := member(ctx, tx, wsID, userID); err != nil {
			return err
		}
		var rounds, epoch int
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT deep_rounds, epoch, state FROM joint_workspaces WHERE id = ?`, wsID).Scan(&rounds, &epoch, &state); err != nil {
			return err
		}
		if state != "active" || rounds >= version.MaxJointDeepRounds {
			return ErrLimit
		}
		res, err := tx.ExecContext(ctx, `UPDATE joint_workspaces SET deep_rounds = deep_rounds + 1 WHERE id = ? AND deep_rounds < ?`, wsID, version.MaxJointDeepRounds)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return ErrLimit
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO joint_points(id, workspace_id, epoch, kind, body, created_at) VALUES(?, ?, ?, 'deep', ?, ?)`,
			uuid.NewString(), wsID, epoch, body, db.Now())
		return err
	})
}

func (s *Service) Revoke(ctx context.Context, userID, wsID string) (int, error) {
	var epoch int
	err := s.DB.WithWrite(ctx, func(tx *sql.Tx) error {
		var buyer string
		if err := tx.QueryRowContext(ctx, `SELECT buyer_user_id, epoch FROM joint_workspaces WHERE id = ?`, wsID).Scan(&buyer, &epoch); err != nil {
			return err
		}
		if buyer != userID {
			return ErrState
		}
		epoch++
		_, err := tx.ExecContext(ctx, `UPDATE joint_workspaces SET epoch = ?, state = 'revoked' WHERE id = ?`, epoch, wsID)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE short_links SET revoked = 1 WHERE workspace_id = ? AND epoch < ?`, wsID, epoch)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(id, actor_id, action, entity, entity_id, detail, created_at) VALUES(?, ?, 'joint.revoke', 'workspace', ?, ?, ?)`,
			uuid.NewString(), userID, wsID, fmt.Sprintf(`{"epoch":%d}`, epoch), db.Now())
		return err
	})
	return epoch, err
}

func (s *Service) Visible(ctx context.Context, userID, wsID string) ([]byte, error) {
	var epoch int
	var state string
	err := s.DB.Read().QueryRowContext(ctx, `
SELECT w.epoch, w.state FROM joint_workspaces w
JOIN joint_members m ON m.workspace_id = w.id
WHERE w.id = ? AND m.user_id = ?`, wsID, userID).Scan(&epoch, &state)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Read().QueryContext(ctx, `SELECT kind, body, created_at FROM joint_points WHERE workspace_id = ? AND epoch = ? ORDER BY created_at`, wsID, epoch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type point struct {
		Kind, Body, Created string
	}
	var points []point
	for rows.Next() {
		var p point
		if err := rows.Scan(&p.Kind, &p.Body, &p.Created); err != nil {
			return nil, err
		}
		points = append(points, p)
	}
	return json.Marshal(map[string]any{"id": wsID, "epoch": epoch, "state": state, "points": points, "notice": "撤回只使舊連結失效。已下載與截圖無法收回。"})
}

func member(ctx context.Context, tx *sql.Tx, wsID, userID string) error {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM joint_members WHERE workspace_id = ? AND user_id = ? AND consented_at IS NOT NULL`, wsID, userID).Scan(&n)
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrState
	}
	return nil
}

func token() (string, error) {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

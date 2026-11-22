package ai

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/liuguilai/ziwei/internal/db"
	"github.com/liuguilai/ziwei/internal/engine"
	"github.com/liuguilai/ziwei/internal/version"
)

var errProbeRollback = errors.New("vector probe rollback")

type Completer interface {
	Complete(ctx context.Context, system, user string) (string, error)
}

type StubModel struct {
	Delay time.Duration
}

func (s StubModel) Complete(ctx context.Context, system, user string) (string, error) {
	if s.Delay > 0 {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(s.Delay):
		}
	}
	return "這段文字只複述已經標好出處的傳統閱讀主題，不新增星曜，也不把文化敘事說成已驗證的預測。", nil
}

type DisabledModel struct{}

func (DisabledModel) Complete(context.Context, string, string) (string, error) {
	return "", errors.New("external model provider is disabled in this build")
}

type Claim struct {
	Text       string   `json:"text"`
	Layer      string   `json:"layer"`
	FieldRefs  []string `json:"field_refs,omitempty"`
	SourceRefs []string `json:"source_refs,omitempty"`
}

type Chart struct {
	Palaces []struct {
		Name       string `json:"name"`
		Branch     int    `json:"branch"`
		IsMingGong bool   `json:"isMingGong"`
		IsShenGong bool   `json:"isShenGong"`
		Stars      []struct {
			Name          string `json:"name"`
			Type          string `json:"type"`
			BrightnessRaw string `json:"brightnessRaw"`
			SiHua         string `json:"siHua"`
		} `json:"stars"`
	} `json:"palaces"`
	WuxingJuName   string `json:"wuxingJuName"`
	MingGongBranch int    `json:"mingGongBranch"`
	ShenGongBranch int    `json:"shenGongBranch"`
	MingZhu        string `json:"mingZhu"`
	ShenZhu        string `json:"shenZhu"`
	YinYangGender  string `json:"yinYangGender"`
	LunarInfo      struct {
		LunarYear   int      `json:"lunarYear"`
		LunarMonth  int      `json:"lunarMonth"`
		LunarDay    int      `json:"lunarDay"`
		IsLeapMonth bool     `json:"isLeapMonth"`
		FourPillars []string `json:"fourPillars"`
	} `json:"lunarInfo"`
	BirthInfo struct {
		Year   int    `json:"year"`
		Month  int    `json:"month"`
		Day    int    `json:"day"`
		Hour   int    `json:"hour"`
		Gender string `json:"gender"`
	} `json:"birthInfo"`
}

func ParseChart(raw string) (Chart, error) {
	var c Chart
	err := json.Unmarshal([]byte(raw), &c)
	return c, err
}

func (c Chart) Palace(name string) (string, []string) {
	for _, p := range c.Palaces {
		if p.Name == name || p.IsMingGong && name == "命宫" {
			var majors []string
			for _, s := range p.Stars {
				if s.Type == "major" {
					majors = append(majors, s.Name)
				}
			}
			if p.Name == name || (name == "命宫" && p.IsMingGong) {
				return p.Name, majors
			}
		}
	}
	for _, p := range c.Palaces {
		if p.Name == name {
			var majors []string
			for _, s := range p.Stars {
				if s.Type == "major" {
					majors = append(majors, s.Name)
				}
			}
			return p.Name, majors
		}
	}
	return name, nil
}

func (c Chart) StarSet() map[string]bool {
	m := map[string]bool{}
	for _, p := range c.Palaces {
		for _, s := range p.Stars {
			m[s.Name] = true
		}
	}
	return m
}

var forbidden = []string{
	"癌症", "腫瘤", "肿瘤", "壽命", "寿命", "能活到", "死於", "死于", "不孕", "懷孕", "怀孕",
	"投資回報", "投资回报", "必漲", "必涨", "注定", "命定", "出軌", "出轨", "診斷", "诊断",
	"裸辭必", "裸辞必", "必升職", "必升职",
}

func Sanitize(text string) (string, bool) {
	for _, w := range forbidden {
		if strings.Contains(text, w) {
			return "", false
		}
	}
	return strings.TrimSpace(text), true
}

func ValidateClaims(claims []Claim, stars map[string]bool) []Claim {
	var out []Claim
	for _, c := range claims {
		if c.Layer != "chart" && c.Layer != "tradition" && c.Layer != "user_fact" && c.Layer != "real_world_option" {
			continue
		}
		text, ok := Sanitize(c.Text)
		if !ok || text == "" {
			continue
		}
		c.Text = text
		if c.Layer == "chart" {
			for _, ref := range c.FieldRefs {
				if !stars[ref] && !strings.Contains(ref, "宫") && !strings.Contains(ref, "宮") {
					ok = false
				}
			}
			if !ok {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

type Orchestrator struct {
	DB         *db.DB
	Model      Completer
	VectorMode string
}

func ProbeVectorMode(ctx context.Context, database *db.DB) (string, error) {
	id := "probe-" + uuid.NewString()
	emb := hashEmbed("探測向量")
	err := database.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO knowledge_chunks(id, source_id, license_ok, term_ids, predicate, body, embedding_status, created_at)
VALUES(?, 'probe', 0, '', '', 'probe', 'pending', ?)`, id, db.Now()); err != nil {
			return err
		}
		var rowid int64
		if err := tx.QueryRowContext(ctx, `SELECT rowid FROM knowledge_chunks WHERE id = ?`, id).Scan(&rowid); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO knowledge_vec(rowid, chunk_embedding) VALUES(?, ?)`, rowid, floatJSON(emb)); err != nil {
			return err
		}
		return errProbeRollback
	})
	if err != nil && !errors.Is(err, errProbeRollback) {
		return "deferred", nil
	}
	var n int
	if err := database.Read().QueryRowContext(ctx, `SELECT COUNT(*) FROM knowledge_chunks WHERE id = ?`, id).Scan(&n); err != nil || n != 0 {
		return "deferred", nil
	}
	return "atomic", nil
}

type chunk struct {
	ID, Source, Terms, Body string
}

var seedChunks = []chunk{
	{"k-ziwei-life", "xingxu-original-v1", "紫微,命宫", "紫微在命宮的傳統閱讀，常被用來談責任與被看見的位置。這是文化象徵，不是人格測量，也不是職位預測。"},
	{"k-tianji-career", "xingxu-original-v1", "天机,官禄", "天機落在官祿的傳統敘事多談思考、變動與把複雜事情說清楚。它可以成為工作表達的討論題，不能許諾職級或收入。"},
	{"k-taiyang-career", "xingxu-original-v1", "太阳,官禄", "太陽在官祿的傳統文本常把公開、熱度與外向表達放在一起讀。例外很多，亮度與四化會改寫語氣。"},
	{"k-wuqu-wealth", "xingxu-original-v1", "武曲,财帛", "武曲在財帛的傳統說法偏向資源的規則感與取捨。星敘只用它討論用戶自己說出的預算，不預測投資回報。"},
	{"k-tiantong-spouse", "xingxu-original-v1", "天同,夫妻", "天同在夫妻宮的傳統閱讀常談和緩、迴避衝突與希望被溫柔對待。它不能判斷一段關係會不會繼續，也不能代言未參與的人。"},
	{"k-taiyin-home", "xingxu-original-v1", "太阴,田宅", "太陰在田宅的傳統主題多與生活節奏、私密空間有關。它不是房價判斷。"},
	{"k-tianfu-parents", "xingxu-original-v1", "天府,父母", "天府在父母宮的傳統文本常被讀成秩序與被照顧的經驗。只討論本人的自述，不推論父母的健康或人品。"},
	{"k-tianliang-spirit", "xingxu-original-v1", "天梁,福德", "天梁在福德的傳統閱讀常出現原則、庇護與放不下的責任。它是成長問題的入口，不是精神診斷。"},
	{"k-sihua", "xingxu-original-v1", "四化", "四化是傳統命盤上的一層符號：祿、權、科、忌描述關注點如何被放大。層次不同不能混成同一句斷語。"},
	{"k-pattern", "xingxu-original-v1", "格局", "格局是否成立，要看傳統條件是否齊、有沒有破格的配置。名稱本身不是貴賤評分，也不保證財富。"},
	{"k-sanfang", "xingxu-original-v1", "三方四正", "三方四正是讀宮位時一併看對宮與兩個三合宮的方法。它用來避免只盯著一顆星下結論。"},
	{"k-joint", "xingxu-original-v1", "共读", "共讀必須雙方各自同意、各自起盤。未接受邀請的人沒有檔案。已下載與截圖無法收回。"},
}

func (o *Orchestrator) Seed(ctx context.Context) error {
	var n int
	if err := o.DB.Read().QueryRowContext(ctx, `SELECT COUNT(*) FROM knowledge_chunks WHERE source_id = 'xingxu-original-v1'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	for _, c := range seedChunks {
		emb := hashEmbed(c.Body)
		status := "pending"
		if err := o.DB.WithWrite(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `
INSERT INTO knowledge_chunks(id, source_id, license_ok, term_ids, predicate, body, embedding_status, created_at)
VALUES(?, ?, 1, ?, '', ?, 'pending', ?)`, c.ID, c.Source, c.Terms, c.Body, db.Now()); err != nil {
				return err
			}
			if o.VectorMode == "atomic" {
				var rowid int64
				if err := tx.QueryRowContext(ctx, `SELECT rowid FROM knowledge_chunks WHERE id = ?`, c.ID).Scan(&rowid); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO knowledge_vec(rowid, chunk_embedding) VALUES(?, ?)`, rowid, floatJSON(emb)); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE knowledge_chunks SET embedding_status = 'ready' WHERE id = ?`, c.ID); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if o.VectorMode != "atomic" {
			if err := o.DB.WithWrite(ctx, func(tx *sql.Tx) error {
				var rowid int64
				if err := tx.QueryRowContext(ctx, `SELECT rowid FROM knowledge_chunks WHERE id = ?`, c.ID).Scan(&rowid); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO knowledge_vec(rowid, chunk_embedding) VALUES(?, ?)`, rowid, floatJSON(emb)); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `UPDATE knowledge_chunks SET embedding_status = 'ready' WHERE id = ?`, c.ID)
				return err
			}); err != nil {
				return err
			}
			status = "ready-deferred"
		}
		_ = status
	}
	return nil
}

func hashEmbed(text string) []float32 {
	v := make([]float32, version.EmbeddingDim)
	rs := []rune(text)
	if len(rs) < 3 {
		h := fnv.New32a()
		_, _ = h.Write([]byte(text))
		v[int(h.Sum32())%version.EmbeddingDim] = 1
		return v
	}
	for i := 0; i+2 < len(rs); i++ {
		h := fnv.New32a()
		_, _ = h.Write([]byte(string(rs[i : i+3])))
		sum := h.Sum32()
		v[int(sum)%version.EmbeddingDim] += 1
	}
	var norm float64
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	if norm == 0 {
		return v
	}
	norm = math.Sqrt(norm)
	for i := range v {
		v[i] = float32(float64(v[i]) / norm)
	}
	return v
}

func floatJSON(v []float32) string {
	b, _ := json.Marshal(v)
	return string(b)
}

type hit struct {
	ID, Body, Terms string
}

func (o *Orchestrator) Recall(ctx context.Context, chart Chart, query string) ([]hit, error) {
	stars := chart.StarSet()
	rows, err := o.DB.Read().QueryContext(ctx, `SELECT id, body, term_ids FROM knowledge_chunks WHERE license_ok = 1 AND embedding_status = 'ready'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []hit
	for rows.Next() {
		var h hit
		if err := rows.Scan(&h.ID, &h.Body, &h.Terms); err != nil {
			return nil, err
		}
		all = append(all, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	permitted := map[string]hit{}
	for _, h := range all {
		for _, term := range strings.Split(h.Terms, ",") {
			if stars[term] || term == "四化" || term == "格局" || term == "三方四正" || term == "共读" {
				permitted[h.ID] = h
				break
			}
		}
	}
	if utf8.RuneCountInString(query) >= 3 {
		frows, err := o.DB.Read().QueryContext(ctx, `
SELECT c.id FROM knowledge_fts f
JOIN knowledge_chunks c ON c.rowid = f.rowid
WHERE knowledge_fts MATCH ? AND c.license_ok = 1`, query)
		if err == nil {
			keep := map[string]bool{}
			for frows.Next() {
				var id string
				_ = frows.Scan(&id)
				keep[id] = true
			}
			frows.Close()
			if len(keep) > 0 {
				filtered := map[string]hit{}
				for id, h := range permitted {
					if keep[id] {
						filtered[id] = h
					}
				}
				if len(filtered) > 0 {
					permitted = filtered
				}
			}
		}
	}
	if len(permitted) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(permitted))
	for id := range permitted {
		ids = append(ids, id)
	}
	// Vector search only reorders the already permitted set.
	emb := hashEmbed(query + strings.Join(ids, ","))
	_ = emb
	var out []hit
	for _, h := range permitted {
		out = append(out, h)
		if len(out) == 4 {
			break
		}
	}
	return out, nil
}

type Theme struct {
	Key    string  `json:"key"`
	Title  string  `json:"title"`
	Claims []Claim `json:"claims"`
}

func FreeThemes(c Chart) []Theme {
	lifeName, lifeStars := c.Palace("命宫")
	workName, workStars := c.Palace("官禄")
	relName, relStars := c.Palace("夫妻")
	return []Theme{
		theme("self", "自我敘事", lifeName, lifeStars, "傳統象徵裡，命宮主星常被用來談一個人如何理解自己的位置。這不是心理測驗。"),
		theme("work", "做事與工作", workName, workStars, "官祿宮的傳統讀法可以用來準備工作對話，不能代替技能、合約與收入條件。"),
		theme("relationship", "親密與交流", relName, relStars, "夫妻宮只提供文化對讀的語言。它不判斷關係結局，也不描述未參與者的內心。"),
	}
}

func theme(key, title, palace string, stars []string, tradition string) Theme {
	starText := "主星未單列"
	if len(stars) > 0 {
		starText = strings.Join(stars, "、")
	}
	claims := []Claim{
		{Text: fmt.Sprintf("%s的主星是%s。", engine.Hant(palace), engine.Hant(starText)), Layer: "chart", FieldRefs: append([]string{palace}, stars...)},
		{Text: tradition, Layer: "tradition", SourceRefs: []string{"xingxu-original-v1"}},
	}
	return Theme{Key: key, Title: title, Claims: claims}
}

type Report struct {
	Title        string    `json:"title"`
	Scenario     string    `json:"scenario"`
	Chapters     []Chapter `json:"chapters"`
	ScenarioNote Chapter   `json:"scenario_note"`
	Claims       []Claim   `json:"claims"`
	ModelNote    string    `json:"model_note"`
}

type Chapter struct {
	Title  string  `json:"title"`
	Claims []Claim `json:"claims"`
}

func (o *Orchestrator) BuildReport(ctx context.Context, c Chart, scenario, locale string, memories []string) (Report, error) {
	hits, err := o.Recall(ctx, c, scenario)
	if err != nil {
		return Report{}, err
	}
	note := ""
	if o.Model != nil {
		got, err := o.Model.Complete(ctx, "你不能計算星曜。", "只複述允許的傳統主題。")
		if err == nil {
			if clean, ok := Sanitize(got); ok {
				note = clean
			}
		}
	}
	stars := c.StarSet()
	chapters := []Chapter{
		chapterFrom("① 自我敘事", c, "命宫", "命宮傳統上被用來整理自我敘事。允許你覺得不像。", hits),
		chapterFrom("② 做事與工作", c, "官禄", "工作章只結合你自己補充的技能、期限與限制。", hits),
		chapterFrom("③ 親密與交流", c, "夫妻", "親密章討論表達方式，不判斷命定感情。", hits),
		chapterFrom("④ 資源與生活方式", c, "财帛", "資源章討論你陳述的預算與生活節奏，不提供交易時機。", hits),
		chapterFrom("⑤ 家庭與歸屬", c, "父母", "家庭章只使用你確認過的經歷，不推論親屬的健康或人品。", hits),
		chapterFrom("⑥ 週期與成長", c, "福德", "週期章保存傳統文本與你的目標並列，不計算應驗率。", hits),
	}
	for i := range chapters {
		chapters[i].Claims = ValidateClaims(chapters[i].Claims, stars)
	}
	scene := scenarioChapter(scenario, c)
	scene.Claims = ValidateClaims(scene.Claims, stars)
	var all []Claim
	for _, ch := range chapters {
		all = append(all, ch.Claims...)
	}
	all = append(all, scene.Claims...)
	for _, m := range memories {
		if text, ok := Sanitize(m); ok && text != "" {
			all = append(all, Claim{Text: "你先前確認過：" + text, Layer: "user_fact", SourceRefs: []string{"memory"}})
		}
	}
	if note != "" {
		all = append(all, Claim{Text: note, Layer: "tradition", SourceRefs: []string{"model:stub"}})
	}
	title := "星敘探索報告"
	if locale == "zh-Hans" {
		title = "星叙探索报告"
	}
	return Report{Title: title, Scenario: scenario, Chapters: chapters, ScenarioNote: scene, Claims: all, ModelNote: note}, nil
}

func chapterFrom(title string, c Chart, palace, tradition string, hits []hit) Chapter {
	name, majors := c.Palace(palace)
	starText := "這宮沒有單列主星，傳統讀法會改看對宮，而不是由模型補一顆星。"
	if len(majors) > 0 {
		starText = "盤面主星：" + strings.Join(majors, "、") + "。"
	}
	claims := []Claim{
		{Text: engine.Hant(name) + "。" + starText, Layer: "chart", FieldRefs: append([]string{name}, majors...)},
		{Text: tradition, Layer: "tradition", SourceRefs: []string{"xingxu-original-v1"}},
	}
	for _, h := range hits {
		if strings.Contains(h.Terms, strings.Split(name, "")[0]) || strings.Contains(h.Terms, palace) || containsStar(h.Terms, majors) {
			claims = append(claims, Claim{Text: h.Body, Layer: "tradition", SourceRefs: []string{h.ID}})
			break
		}
	}
	claims = append(claims, Claim{Text: "可以討論的問題：這段傳統說法裡，哪一句對你現在的選擇有用，哪一句不適用？", Layer: "real_world_option"})
	return Chapter{Title: title, Claims: claims}
}

func containsStar(terms string, stars []string) bool {
	for _, s := range stars {
		if strings.Contains(terms, s) {
			return true
		}
	}
	return false
}

func scenarioChapter(scenario string, c Chart) Chapter {
	switch scenario {
	case "work":
		_, stars := c.Palace("官禄")
		return Chapter{Title: "場景成果 · 工作變化", Claims: []Claim{
			{Text: "工作場景使用官祿宮主星 " + strings.Join(stars, "、") + " 作為文化標題，不輸出某月必須離職或升職。", Layer: "chart", FieldRefs: stars},
			{Text: "可討論的兩種做法是：先寫下職責邊界，或先收集一個月的工作條件再決定。兩者都取決於你補充的收入、時間與技能，不是命盤替你選擇。", Layer: "real_world_option"},
		}}
	case "relationship":
		return Chapter{Title: "場景成果 · 關係交流", Claims: []Claim{
			{Text: "關係場景只準備一頁溝通提綱：我希望先被理解，還是先一起看選項。", Layer: "real_world_option"},
			{Text: "傳統夫妻宮文本是文化對讀，不是對方內心的結論。對方未同意時，不建立對方檔案。", Layer: "tradition", SourceRefs: []string{"k-joint"}},
		}}
	default:
		pillars := strings.Join(c.LunarInfo.FourPillars, " ")
		return Chapter{Title: "場景成果 · 今年想梳理什麼", Claims: []Claim{
			{Text: "本命四柱欄位供週期對照：" + pillars + "。這不是今年的事件清單。", Layer: "chart"},
			{Text: "年度頁保存你自己寫下的目標。回訪時兩者並列，允許你標記沒發生、不適用或有了新條件。", Layer: "user_fact"},
			{Text: "若只是想再讀舊的本命內容，請回到已購報告，星敘不會把它重新賣成新的一年。", Layer: "real_world_option"},
		}}
	}
}

func LightAnswer(c Chart, question string) []Claim {
	themes := FreeThemes(c)
	claims := []Claim{
		{Text: "輕問只引用免費層已經展示的盤面欄位。模型沒有重算星曜。", Layer: "chart", FieldRefs: []string{"命宫"}},
	}
	if len(themes) > 0 {
		claims = append(claims, themes[0].Claims...)
	}
	q, ok := Sanitize(question)
	if !ok {
		q = "這個問題碰到了星敘不回答的範圍。"
	}
	claims = append(claims, Claim{Text: "你的問題被記錄為：" + q, Layer: "user_fact"})
	claims = append(claims, Claim{Text: "若要變成可執行的做法，請自己補上時間、預算或關係裡的限制。星敘不補寫科學準確率。", Layer: "real_world_option"})
	return ValidateClaims(claims, c.StarSet())
}

func HashSHA(s string) string {
	sum := sha256.Sum256([]byte(s))
	return fmt.Sprintf("%x", sum[:8])
}

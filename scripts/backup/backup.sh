#!/bin/sh
# 统一备份脚本。它不是常驻进程。
# 使用 SQLite VACUUM INTO 得到一致快照，并复制仍被数据库引用的私有文件。
# 若设置 XINGXU_BACKUP_RECIPIENT（age 公钥），快照会加密，明文库文件会被移除。
set -eu
ROOT=$(CDPATH= cd -- "$(dirname "$0")/../.." && pwd)
DATA=${XINGXU_DATA_DIR:-"$ROOT/data"}
OUT=${1:-"$DATA/backups/$(date -u +%Y%m%dT%H%M%SZ)"}
cd "$ROOT"
go run ./cmd/xingxu backup --data "$DATA" --out "$OUT"
echo "备份目录: $OUT"
echo "恢复：把快照放回数据目录，确认 manifest.json 与对象文件后，用同一个二进制启动。"
echo "本脚本的一次成功不代表已经达到 RPO 24 小时 / RTO 4 小时。"

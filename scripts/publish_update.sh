#!/usr/bin/env bash
# 一键同步 Git 代码仓库 + Gitee 数据更新源
#
# 做两件事：
#   1) 把本地代码提交并推送到 Git 仓库（origin = GitHub；若配了 gitee 远端也一并推送）
#   2) 把 data/terraria.db 与新 update.json 推送到 Gitee 数据更新源仓库
#      （默认地址 https://gitee.com/gooder1203/terraria-helper-update/raw/master/update.json）
#
# 用法（Git Bash 里执行）：
#   bash scripts/publish_update.sh                          # Gitee 更新源仓库默认在同级目录 terraria-helper-update
#   bash scripts/publish_update.sh D:/my/terraria-helper-update   # 手动指定 Gitee 更新源仓库路径
#   COMMIT_MSG="fix: xxx" NOTES="更新说明" bash scripts/publish_update.sh
#
# 注意：会真实 commit + push 到公网，执行前请确认已登录对应平台账号。

set -euo pipefail

PROJECT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
UPDATE_REPO="${1:-$(dirname "$PROJECT_DIR")/terraria-helper-update}"
GITEE_UPDATE_CLONE="https://gitee.com/gooder1203/terraria-helper-update.git"
GITEE_RAW_BASE="https://gitee.com/gooder1203/terraria-helper-update/raw/master"
DB_FILE="$PROJECT_DIR/data/terraria.db"
COMMIT_MSG="${COMMIT_MSG:-feat: 分难度掉率、难度可选、旧平台过滤与 NPC 阶段自动升级}"
NOTES="${NOTES:-分难度掉率与数量区间、难度可选、旧平台限定过滤、NPC 阶段修正}"
APP_VERSION="0.2.0"

cd "$PROJECT_DIR"

if [ ! -f "$DB_FILE" ]; then
    echo "找不到知识库：$DB_FILE" >&2
    exit 1
fi

# ---------- 1. 提交并推送代码到 Git 仓库 ----------
echo "==> [1/3] 提交并推送代码到 Git 仓库（origin）"
git add -A
if git diff --cached --quiet; then
    echo "    代码无改动，跳过提交"
else
    git commit -m "$COMMIT_MSG"
fi
git push origin "$(git branch --show-current)"

# 若传了 GITEE_CODE_REMOTE，或已配置名为 gitee 的代码远端，也一并推送
if [ -n "${GITEE_CODE_REMOTE:-}" ]; then
    if git remote get-url gitee >/dev/null 2>&1; then
        git remote set-url gitee "$GITEE_CODE_REMOTE"
    else
        git remote add gitee "$GITEE_CODE_REMOTE"
    fi
fi
if git remote get-url gitee >/dev/null 2>&1; then
    echo "    检测到 gitee 代码远端，同步推送..."
    git push gitee "$(git branch --show-current)"
fi

# ---------- 2. 准备 Gitee 更新源仓库与 update.json ----------
DB_SHA="$(sha256sum "$DB_FILE" | awk '{print $1}')"
DB_VER="$(python3 -c "import sqlite3,sys; print(sqlite3.connect(sys.argv[1]).execute(\"SELECT value FROM meta WHERE key='data_version'\").fetchone()[0])" "$DB_FILE")"
RELEASE_DATE="${RELEASE_DATE:-$(date +%Y-%m-%d)}"

echo "==> [2/3] 准备 Gitee 数据更新源（data_version=$DB_VER, sha256=$DB_SHA）"
if [ ! -d "$UPDATE_REPO/.git" ]; then
    echo "    未找到本地更新源仓库：$UPDATE_REPO，正在克隆..."
    git clone "$GITEE_UPDATE_CLONE" "$UPDATE_REPO"
fi

(
    cd "$UPDATE_REPO"
    # 更新源仓库使用 master 分支，与内置 raw 直链保持一致
    current_branch="$(git branch --show-current)"
    if [ "$current_branch" != "master" ]; then
        git checkout master
    fi
    git pull --ff-only origin master

    cp "$DB_FILE" ./terraria.db

    python3 - "$DB_VER" "$RELEASE_DATE" "$GITEE_RAW_BASE/terraria.db" "$DB_SHA" "$APP_VERSION" "$NOTES" <<'PY'
import json, sys

ver, date, url, sha, app_ver, notes = sys.argv[1:7]
manifest = {
    "data_version": ver,
    "release_date": date,
    "db_url": url,
    "db_sha256": sha,
    "app_version": app_ver,
    "installer_url": "",
    "notes": notes,
}
with open("update.json", "w", encoding="utf-8") as f:
    json.dump(manifest, f, ensure_ascii=False, indent=2)
    f.write("\n")
print("    update.json 内容：")
print(json.dumps(manifest, ensure_ascii=False, indent=2))
PY

    # ---------- 3. 提交并推送 Gitee 更新源 ----------
    echo "==> [3/3] 提交并推送 Gitee 更新源"
    git add update.json terraria.db
    if git diff --cached --quiet; then
        echo "    更新源无改动，跳过提交"
    else
        git commit -m "chore: 更新知识库到 $DB_VER"
        git push origin master
    fi
)

echo ""
echo "全部完成 ✅  data_version=$DB_VER"
echo "内网/国内更新清单：${GITEE_RAW_BASE}/update.json"
echo "新 db SHA256：$DB_SHA"

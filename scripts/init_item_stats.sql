-- init_item_stats.sql
-- 给 items 表加武器数值列，供悬浮信息框（仿游戏内物品提示）展示。
-- 一次性脚本：首次执行一次即可。重复执行会报 Duplicate column name，属正常——
-- MySQL 的 ALTER TABLE ADD COLUMN 不支持 IF NOT EXISTS，列已存在就会报重复。
-- 下面已把 8 列拆成独立语句，重复执行时只有已存在的列报 duplicate，不影响其他列。
-- 执行前可先跑第 1 段诊断查询，看哪些列已经存在。
--
-- 用法：在 SQLyog / MySQL 客户端执行。
--
-- 字段说明：
--   damage / defense / rare / sell : 原版 + 灾厄都能抓
--   crit / knockback / use_time    : 原版 Cargo 无此字段，仅灾厄 wikitext 有（原版留 0）
--   damage_type                    : 近战/远程/魔法/召唤，仅灾厄 infobox 的 damagetype 有
--
-- 数值来源：
--   原版 → 中文 wiki Cargo Items 表（fetch_item_stats_vanilla.go）
--   灾厄 → 灾厄英文 wiki 的 {{item infobox}}（fetch_item_stats_calamity.go）

-- 诊断：列出本脚本涉及的列中，哪些已经存在（information_schema 可读，不依赖某列存在）
SELECT COLUMN_NAME, COLUMN_TYPE
FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA = DATABASE()
  AND TABLE_NAME = 'items'
  AND COLUMN_NAME IN ('damage','defense','rare','sell','crit','knockback','use_time','damage_type');

-- 逐列添加：已存在的列会单独报 Duplicate column，可忽略，不影响其他列
ALTER TABLE items ADD COLUMN damage INT DEFAULT 0 COMMENT '伤害';
ALTER TABLE items ADD COLUMN defense INT DEFAULT 0 COMMENT '防御';
ALTER TABLE items ADD COLUMN rare INT DEFAULT 0 COMMENT '稀有度 0-11';
ALTER TABLE items ADD COLUMN sell BIGINT DEFAULT 0 COMMENT '售价(铜币)';
ALTER TABLE items ADD COLUMN crit INT DEFAULT 0 COMMENT '暴击%(仅灾厄)';
ALTER TABLE items ADD COLUMN knockback INT DEFAULT 0 COMMENT '击退(仅灾厄)';
ALTER TABLE items ADD COLUMN use_time INT DEFAULT 0 COMMENT '使用时间tick(仅灾厄)';
ALTER TABLE items ADD COLUMN damage_type VARCHAR(32) DEFAULT '' COMMENT '伤害类型(仅灾厄)';

-- 校验：看各列的填充覆盖率（value=0 表示未抓到或本身为 0）
SELECT
  source,
  COUNT(*) AS total,
  SUM(damage > 0) AS has_damage,
  SUM(rare > 0) AS has_rare,
  SUM(sell > 0) AS has_sell,
  SUM(crit > 0) AS has_crit,
  SUM(use_time > 0) AS has_use_time
FROM items
GROUP BY source;

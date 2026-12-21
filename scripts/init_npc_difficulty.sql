-- init_npc_difficulty.sql
-- 给 npcs 表加难度档位列，补齐三档之外的高难度数值。
-- 一次性脚本：MySQL 的 ALTER TABLE ADD COLUMN 不支持 IF NOT EXISTS，
-- 重复执行只有已存在的列报 Duplicate column，属正常，不影响其他列。
--
-- 用法：在 SQLyog / MySQL 客户端执行。
--
-- 加的 7 列分两组：
--   A. 灾厄复仇/死亡（source='calamity'）—— 来自灾厄 wiki 的 {{dv}} 模板位置 3/5，是精确数值
--      life_revengeance / damage_revengeance / life_death / damage_death
--   B. 原版传奇（source='vanilla'）—— 传奇档无独立数值，按原版 wiki 倍率表从经典档推算
--      life_legendary          = 普通生命 × 4      （难度因子 4）
--      damage_legendary        = 普通伤害 × 3      （敌人弹幕伤害倍率）
--      damage_contact_legendary= 普通伤害 × 5.33   （敌人接触伤害倍率）
--      注意：库里 damage 是"最高单击伤害"，无法区分接触/弹幕，两个估算列都基于它推算，
--            供战斗顾问参考，不是 wiki 精确值。
--
-- 难度链：经典 → 专家 → 复仇 → 大师 → 死亡 → 传奇 → 恶意
--   传奇 = 大师 + 天顶种子（For the Worthy / Get fixed boi），原版真实第五档
--   恶意 = 死亡 + 天顶种子，灾厄最高组合档
--   灾厄传奇/恶意无统一倍率、infobox 无字段，本脚本暂不处理（留空）。

-- 诊断：列出本脚本涉及的列中，哪些已经存在
SELECT COLUMN_NAME, COLUMN_TYPE
FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA = DATABASE()
  AND TABLE_NAME = 'npcs'
  AND COLUMN_NAME IN (
    'life_revengeance','damage_revengeance','life_death','damage_death',
    'life_legendary','damage_legendary','damage_contact_legendary');

-- A. 灾厄复仇/死亡档（精确数值，fetch_npc_stats_calamity.go 回填）
ALTER TABLE npcs ADD COLUMN life_revengeance INT DEFAULT 0 COMMENT '复仇模式生命(灾厄)';
ALTER TABLE npcs ADD COLUMN damage_revengeance INT DEFAULT 0 COMMENT '复仇模式伤害(灾厄)';
ALTER TABLE npcs ADD COLUMN life_death INT DEFAULT 0 COMMENT '死亡模式生命(灾厄)';
ALTER TABLE npcs ADD COLUMN damage_death INT DEFAULT 0 COMMENT '死亡模式伤害(灾厄)';

-- B. 原版传奇档（倍率推算，fill_npc_legendary.go 回填）
ALTER TABLE npcs ADD COLUMN life_legendary INT DEFAULT 0 COMMENT '传奇模式生命(原版,普通×4)';
ALTER TABLE npcs ADD COLUMN damage_legendary INT DEFAULT 0 COMMENT '传奇模式弹幕伤害(原版,普通×3)';
ALTER TABLE npcs ADD COLUMN damage_contact_legendary INT DEFAULT 0 COMMENT '传奇模式接触伤害(原版,普通×5.33)';

-- 校验：看各列的填充覆盖率
SELECT
  source,
  COUNT(*) AS total,
  SUM(life_revengeance > 0) AS has_revengeance,
  SUM(life_death > 0) AS has_death,
  SUM(life_legendary > 0) AS has_legendary
FROM npcs
GROUP BY source;

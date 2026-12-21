USE terraria;

-- ============================================================
-- 同义词映射表：俗称/别名 → 正式名（canonical）
-- 作用：补关键词 RAG 的固有短板——玩家说"肉山"，wiki 写"血肉墙"，
--       直接 LIKE 匹配全落空；检索前用本表把俗称扩展成正式名再查。
-- 配套代码：internal/kb/mysql.go 的 expandKeyword() / likeOR()
-- 用法：在任意 MySQL 客户端执行本脚本，可重复执行（幂等）
-- ============================================================

-- ------------------------------------------------------------
-- 一、建表（IF NOT EXISTS：已存在则不改动，直接灌数）
-- ------------------------------------------------------------
-- 关键：只存"单向映射"（俗称→正式名）即可，不必反向各存一行。
-- 因为 expandKeyword 是双向查的：
--   SELECT canonical FROM synonyms WHERE alias = ?      （输入俗称找正式名）
--   UNION SELECT alias FROM synonyms WHERE canonical = ? （输入正式名找俗称）
-- 一行数据两个方向都生效。
CREATE TABLE IF NOT EXISTS synonyms (
  id        INT AUTO_INCREMENT PRIMARY KEY,
  alias     VARCHAR(128) NOT NULL COMMENT '俗称/别名/旧译名',
  canonical VARCHAR(128) NOT NULL COMMENT '正式名（须与库内 name_zh 一致）',
  UNIQUE KEY uk_pair (alias, canonical),
  KEY idx_alias (alias),
  KEY idx_canonical (canonical)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='同义词映射：俗称→正式名';
-- 必须显式写 COLLATE=utf8mb4_0900_ai_ci，和 items/npcs 保持一致。
-- 本项目 items/npcs 实际是 utf8mb4_0900_ai_ci（MySQL 8 默认），不是 unicode_ci。
-- 跨表比较（如校验查询的 s.canonical = npcs.name_zh）两边排序规则必须一致，
-- 否则报 Illegal mix of collations。写死排序规则最省心。
-- 教训：改排序规则前先查 information_schema.TABLES 确认目标表实际值，别凭报错顺序猜。

-- ------------------------------------------------------------
-- 二、灌数（INSERT IGNORE：重复执行跳过已存在的行，不报错）
-- ------------------------------------------------------------
-- 注意：canonical 必须和数据库里存的中文名一致，否则扩展后照样 LIKE 不到。
--       末尾附了校验查询，可检查每条 canonical 是否命中 items/npcs。
INSERT IGNORE INTO synonyms (alias, canonical) VALUES
-- 原版 Boss：俗称 → 正式中文名
('肉山',       '血肉墙'),
('血肉之墙',   '血肉墙'),
('月总',       '月亮领主'),
('月球领主',   '月亮领主'),
('蜂后',       '蜂王'),
('蜜蜂女王',   '蜂王'),
('大眼珠子',   '克苏鲁之眼'),
('双子',       '双子魔眼'),
('机械眼睛',   '双子魔眼'),
('机械骷髅',   '机械骷髅王'),
('机械蠕虫',   '毁灭者'),
('机械毁灭者', '毁灭者'),
('花后',       '世纪之花'),
('大花',       '世纪之花'),
('猪鲨',       '猪龙鱼公爵'),
('猪龙',       '猪龙鱼公爵'),
('邪教徒',     '拜月教邪教徒'),
('月教',       '拜月教邪教徒'),

-- 原版物品/材料：常见简称
('永夜',       '永夜刃'),
('永夜之刃',   '永夜刃'),
('永夜剑',     '永夜刃'),
('泰拉之刃',   '泰拉刃'),
('南瓜',       '南瓜'),

-- 灾厄 Boss：俗称 → 英文正式名（攻略文档以英文入库，canonical 必须能被 documents LIKE 到）
-- 关键：documents 里存的是 "Guide:Supreme Witch, Calamitas strategies"，
--       所以 canonical 必须是英文 "Calamitas" 才能命中；中文名只用于回答呈现，不用于检索。
-- 注意：早期版本曾用中文"至尊女巫，灾厄"作 canonical，那些行对英文文档无效，需删掉。
('至尊灾厄',     'Calamitas'),
('至尊卡拉米塔斯','Calamitas'),
('超级灾厄',     'Calamitas'),
('灾厄女巫',     'Calamitas'),
('至尊女巫',     'Calamitas');

-- 重要原则：canonical 必须是 npcs/items 里真实存的 name_zh，不能凭"感觉更正式"写。
-- 2026-12-18 实测教训：初稿把永夜刃写成"永夜之刃"、泰拉刃写成"泰拉之刃"、
-- 蜂王写成"蜂后"、双子魔眼写成"双子"、机械骷髅王写成"机械骷髅"、
-- 毁灭者写成"机械毁灭者"，校验查询全部 0 命中。
-- 因为 expandKeyword 双向查，只要 alias 和 canonical 任一方向对得上库里真名即可生效。
-- 加新别名前：先 SELECT name_zh FROM npcs/items WHERE ... 确认真名，再填 canonical。

-- 灾厄 Boss：留空位——按你库里汉化包的实际译名填，别照抄我编的示例。
-- 查法：SELECT name, name_zh FROM npcs WHERE source='calamity' AND name_zh LIKE '%关键词%';
-- 确认正式译名后，按 ('玩家俗称', '库里的正式译名') 格式往下加，例如：
-- ('灾厄女王', '灾厄女神'),   ← 仅为格式示例，实际名字请用上面的查询核对
-- 我不硬编灾厄译名，是因为汉化包版本不同译名会变，写错反而污染检索。

-- ------------------------------------------------------------
-- 三、校验（执行后看 hit 列：>0 表示该正式名在库里能查到）
-- ------------------------------------------------------------
-- 若某行 npc_hit 和 item_hit 都是 0，说明 canonical 写错了（库里没这个名字），
-- 用 SELECT name_zh FROM npcs WHERE name_zh LIKE '%关键词%' 查正确写法再改。
SELECT
  s.alias,
  s.canonical,
  (SELECT COUNT(*) FROM npcs  WHERE name_zh = s.canonical OR name = s.canonical) AS npc_hit,
  (SELECT COUNT(*) FROM items WHERE name_zh = s.canonical OR name = s.canonical) AS item_hit,
  CASE WHEN (SELECT COUNT(*) FROM npcs WHERE name_zh = s.canonical OR name = s.canonical)
          + (SELECT COUNT(*) FROM items WHERE name_zh = s.canonical OR name = s.canonical) > 0
       THEN 'OK' ELSE '需修' END AS status
FROM synonyms s
ORDER BY status = '需修', s.id;
-- status 列标「需修」的就是 canonical 对不上库里真名的，重点看这些。

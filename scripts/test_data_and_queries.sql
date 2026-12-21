USE terraria;

-- ============================================================
-- 第一批测试数据 + 三条查询链路验证
-- 目的：验证表结构能正常灌数据、关联查询能跑通
-- 数据为简化示例（数量经过简化），正式数据将从 wiki 抓取
-- ============================================================

-- ------------------------------------------------------------
-- 一、灌入实体表（显式指定 id，方便后面引用）
-- ------------------------------------------------------------

INSERT INTO items (id, source, source_id, name, name_zh, type, stage, description, source_url) VALUES
(1, 'vanilla', 'Copper Shortsword',      'Copper Shortsword',     '铜短剑',   '武器', 'pre-hardmode', '游戏初始武器，攻击 7',              'https://terraria.wiki.gg/wiki/Copper_Shortsword'),
(2, 'vanilla', 'Copper Bar',             'Copper Bar',            '铜锭',     '材料', 'pre-hardmode', '由铜矿熔炼而成',                  'https://terraria.wiki.gg/wiki/Copper_Bar'),
(3, 'vanilla', 'Copper Ore',             'Copper Ore',            '铜矿',     '材料', 'pre-hardmode', '地表与地下常见的矿石',            'https://terraria.wiki.gg/wiki/Copper_Ore'),
(4, 'vanilla', 'Wooden Handle',          'Wooden Handle',         '木柄',     '材料', 'pre-hardmode', '由木材制作，武器配件',            'https://terraria.wiki.gg/wiki/Wooden_Handle'),
(5, 'vanilla', 'Gel',                    'Gel',                   '凝胶',     '材料', 'pre-hardmode', '史莱姆掉落，可制作火把',            'https://terraria.wiki.gg/wiki/Gel'),
(6, 'vanilla', 'Suspicious Looking Eye', 'Suspicious Looking Eye','可疑眼球', '召唤物', 'pre-hardmode', '夜晚使用可召唤克苏鲁之眼',        'https://terraria.wiki.gg/wiki/Suspicious_Looking_Eye');

INSERT INTO npcs (id, source, source_id, name, name_zh, type, environment, spawn_note, stage, source_url) VALUES
(1, 'vanilla', 1, 'Green Slime',      '绿史莱姆',   'enemy', 'Forest',                  '白天在森林地表自然生成',                       'pre-hardmode', 'https://terraria.wiki.gg/wiki/Green_Slime'),
(2, 'vanilla', 8, 'Eye of Cthulhu',   '克苏鲁之眼', 'boss',  'Surface+Night',            '夜晚使用可疑眼球召唤；满足条件时概率自然出现', 'pre-hardmode', 'https://terraria.wiki.gg/wiki/Eye_of_Cthulhu');

-- ------------------------------------------------------------
-- 二、灌入关系表（引用上面的 id）
-- ------------------------------------------------------------

-- 配方 1：铜短剑 = 6 铜锭 + 1 木柄 @ 铁砧
-- 配方 2：铜锭 = 3 铜矿 @ 熔炉
INSERT INTO recipes (id, source, result_item_id, result_count, station, version) VALUES
(1, 'vanilla', 1, 1, '铁砧', '1.4.4'),
(2, 'vanilla', 2, 1, '熔炉', '1.4.4');

INSERT INTO recipe_ingredients (recipe_id, item_id, count) VALUES
(1, 2, 6),
(1, 4, 1),
(2, 3, 3);

-- 掉落：绿史莱姆掉凝胶；克苏鲁之眼掉可疑眼球（简化示例）
INSERT INTO drops (id, source, npc_id, item_id, quantity_min, quantity_max, rate_text, normal, expert, master) VALUES
(1, 'vanilla', 1, 5, 1, 2, '100%', 1, 1, 1),
(2, 'vanilla', 2, 6, 1, 1, '100%', 1, 1, 1);

-- ============================================================
-- 三、三条查询链路（逐条执行，看结果是否符合预期）
-- ============================================================

-- 【链路 1】"铜短剑怎么获得？" —— 合成路径 + 掉落路径

-- 1a. 合成路径：查产物为铜短剑的配方
SELECT '合成' AS 获取方式, r.station AS 制作站, r.result_count AS 产出数量,
       GROUP_CONCAT(CONCAT(i.name_zh, ' x', ri.count) SEPARATOR ' + ') AS 材料
FROM recipes r
JOIN recipe_ingredients ri ON ri.recipe_id = r.id
JOIN items i ON i.id = ri.item_id
WHERE r.result_item_id = 1
GROUP BY r.id, r.station, r.result_count;

-- 1b. 掉落路径：查掉落铜短剑的 NPC（预期：0 行，说明铜短剑只能合成）
SELECT '掉落' AS 获取方式, n.name_zh AS 掉落来源, d.rate_text AS 掉率
FROM drops d
JOIN npcs n ON n.id = d.npc_id
WHERE d.item_id = 1;

-- 1c. 对照：凝胶怎么获得？（预期：掉落路径有 1 行，合成路径 0 行）
SELECT n.name_zh AS 掉落来源, d.quantity_min, d.quantity_max, d.rate_text
FROM drops d
JOIN npcs n ON n.id = d.npc_id
WHERE d.item_id = 5;


-- 【链路 2】"铜锭能合成什么？" —— 两次 JOIN 的反向查询

SELECT i.name_zh AS 材料, ri.count AS 消耗数量,
       result.name_zh AS 可合成, r.station AS 制作站
FROM recipe_ingredients ri
JOIN items i ON i.id = ri.item_id
JOIN recipes r ON r.id = ri.recipe_id
JOIN items result ON result.id = r.result_item_id
WHERE ri.item_id = 2;
-- 预期：1 行 —— 材料=铜锭, 消耗=6, 可合成=铜短剑, 制作站=铁砧


-- 【链路 3】"史莱姆王掉落什么？" —— 本题用绿史莱姆演示

SELECT n.name_zh AS 生物, i.name_zh AS 掉落物,
       d.quantity_min AS 最少, d.quantity_max AS 最多, d.rate_text AS 掉率
FROM drops d
JOIN npcs n ON n.id = d.npc_id
JOIN items i ON i.id = d.item_id
WHERE d.npc_id = 1;
-- 预期：1 行 —— 生物=绿史莱姆, 掉落物=凝胶


-- 【附加】NPC 出现方式字段验证

SELECT name_zh AS 生物, type AS 类型, environment AS 出现环境, spawn_note AS 出现条件
FROM npcs;
-- 预期：能看到 environment 和 spawn_note 两列的值


-- ============================================================
-- 四、如果灌错了想重来（执行这段，再从头跑一遍）
-- ============================================================

-- TRUNCATE TABLE drops;
-- TRUNCATE TABLE recipe_ingredients;
-- TRUNCATE TABLE recipes;
-- TRUNCATE TABLE npcs;
-- TRUNCATE TABLE items;
-- ALTER TABLE items AUTO_INCREMENT = 1;
-- ALTER TABLE npcs AUTO_INCREMENT = 1;

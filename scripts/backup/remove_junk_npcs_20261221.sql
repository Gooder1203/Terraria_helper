-- 删除 5 个误抓垃圾 NPC + 12 条误解析掉落 的备份
-- 时间: 2026-12-21 22:04:59
-- 回退方法（重要：npcs 的 INSERT 用的旧列序，与表真实列序不同，不能直接导回主表）：
--   1) 建临时表 npcs_oldorder，列顺序按本文件 INSERT 的字段顺序（见下方说明），CHARSET=utf8mb4
--   2) 把本文件里 npcs 的 INSERT 里的 npcs 改成 npcs_oldorder 后导入临时表
--   3) INSERT INTO npcs (正确列序) SELECT 对应列 FROM npcs_oldorder（列名一一对应，不要按位置）
--   4) drops 的 12 行可直接导回（列序与表一致）
-- 旧 INSERT 列序: id,source,source_id,name,name_zh,type,environment,spawn_note,stage,source_url,image_url,life,defense,damage,life_expert,life_master,defense_expert,defense_master,damage_expert,damage_master,life_revengeance,damage_revengeance,life_death,damage_death,life_legendary,damage_legendary,damage_contact_legendary,stats_note
-- 真实表列序: 同上但 image_url 移到 damage_contact_legendary 之后、stats_note 之前
-- 注意: Crawlers 的 stats_note 含 8 种宝石爬虫数值，如需保留可单独提取
-- 已验证: 在临时库 terraria_rollback_test 中完整恢复 5 npcs + 12 drops

-- === drops (12 行) ===
INSERT INTO drops VALUES(2152,'calamity',2261,6843,1,3,'7.14%',0,0,0);
INSERT INTO drops VALUES(2153,'calamity',2261,6843,1,3,'8.33%',0,0,0);
INSERT INTO drops VALUES(2178,'calamity',2261,8104,1,1,'2.76%',0,0,0);
INSERT INTO drops VALUES(2273,'calamity',2261,6989,1,1,'2.76%',0,0,0);
INSERT INTO drops VALUES(2500,'calamity',2496,6451,1,1,'1%',0,0,0);
INSERT INTO drops VALUES(2556,'calamity',2446,7788,1,1,'10%',0,0,0);
INSERT INTO drops VALUES(2583,'calamity',2261,7259,1,1,'2.76%',0,0,0);
INSERT INTO drops VALUES(2594,'calamity',2261,7377,1,1,'2.76%',0,0,0);
INSERT INTO drops VALUES(2777,'calamity',2312,8096,1,1,'16.67%',0,0,0);
INSERT INTO drops VALUES(2832,'calamity',2261,7897,1,2,'4.73%',0,0,0);
INSERT INTO drops VALUES(2833,'calamity',2261,7897,1,2,'5.81%',0,0,0);
INSERT INTO drops VALUES(2875,'calamity',2350,8268,1,1,'1%',0,0,0);

-- === npcs (5 行) ===
INSERT INTO npcs VALUES(2261,'calamity','Plants','Plants','植物','','','','','https://calamitymod.wiki.gg/wiki/Plants','',0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,NULL);
INSERT INTO npcs VALUES(2312,'calamity','Crawlers','Crawlers','爬行怪','Enemy','','','','https://calamitymod.wiki.gg/wiki/Crawlers','',0,22,35,0,0,22,22,70,105,0,105,0,105,0,0,0,'1. 黄玉爬虫[部位/子体]：生命=90/180/—/270/—；防御=4；伤害=12/24/36/36/36\n2. 紫水晶爬虫[部位/子体]：生命=75/150/—/225/—；防御=4；伤害=15/30/45/45/45\n3. 蓝宝石爬虫[部位/子体]：生命=120/240/—/360/—；防御=6；伤害=18/36/54/54/54\n4. 翡翠爬虫[部位/子体]：生命=135/270/—/405/—；防御=6；伤害=20/40/60/60/60\n5. 红宝石爬虫[部位/子体]：生命=150/300/—/450/—；防御=8；伤害=23/46/69/69/69\n6. 钻石爬虫[部位/子体]：生命=180/360/—/540/—；防御=10；伤害=24/48/72/72/72\n7. 琥珀爬虫[部位/子体]：生命=150/300/—/450/—；防御=10；伤害=25/50/75/75/75\n8. 水晶爬虫[部位/子体]：生命=400/800/—/1200/—；防御=22；伤害=35/70/105/105/105');
INSERT INTO npcs VALUES(2350,'calamity','Boss','Boss','首领','','','','','https://calamitymod.wiki.gg/wiki/Boss','',0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,NULL);
INSERT INTO npcs VALUES(2446,'calamity','Surface','Surface','地表','','','','','https://calamitymod.wiki.gg/wiki/Surface','',0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,NULL);
INSERT INTO npcs VALUES(2496,'calamity','Trees','Trees','树木','','','','','https://calamitymod.wiki.gg/wiki/Trees','',0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,NULL);

-- Last eligible click in [conversion - 10, conversion). A late click is visible at 35.
WITH clicks(user_id,channel,at_us,available) AS (VALUES
 ('u','first',10,11),('u','late',19,35),('u','excluded',20,20),('v','expired',9,9)),
conversions(id,user_id,at_us) AS (VALUES ('x','u',20),('x','u',20),('y','v',20)),
anchors(cutoff) AS (VALUES (30),(35)),
selected AS (
 SELECT a.cutoff,c.id,t.channel FROM anchors a CROSS JOIN (SELECT DISTINCT * FROM conversions) c
 LEFT JOIN LATERAL (
  SELECT channel FROM clicks WHERE user_id=c.user_id AND available<=a.cutoff
   AND at_us>=c.at_us-10 AND at_us<c.at_us ORDER BY at_us DESC LIMIT 1
 ) t ON true
)
SELECT string_agg(concat_ws('/',cutoff,id,coalesce(channel,'unassigned')),',' ORDER BY cutoff,id)
FROM selected;

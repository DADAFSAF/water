-- Independent reference calculations over synthetic upstream rows.
-- One fact per order, two items. Select revisions before reconstructing the state.
WITH orders(id,amount) AS (VALUES ('O',100::numeric)),
items(order_id,item) AS (VALUES ('O',1),('O',2)),
events(id,order_id,rev,at_us,visible,state) AS (VALUES
 ('p','O',1,5,6,'paid'), ('c','O',1,18,19,'closed'),
 ('c','O',2,22,35,'closed'),('c','O',2,22,35,'closed')),
history(valid_from,valid_to,label) AS (VALUES (0,20,'a'),(20,40,'b')),
anchors(at_us,cutoff) AS (VALUES (19,20),(19,35),(29,35)),
snapshots AS (
 SELECT a.*,o.id,o.amount,e.state,h.label
 FROM anchors a CROSS JOIN orders o
 CROSS JOIN LATERAL (
  SELECT * FROM (
   SELECT DISTINCT ON(id) * FROM events
   WHERE visible<=a.cutoff AND order_id=o.id ORDER BY id,rev DESC
  ) visible_events WHERE at_us<=a.at_us ORDER BY at_us DESC LIMIT 1
 ) e
 JOIN history h ON e.at_us>=h.valid_from AND e.at_us<h.valid_to
 WHERE EXISTS (SELECT 1 FROM items WHERE order_id=o.id)
)
SELECT string_agg(concat_ws('/',at_us,cutoff,id,amount,state,label),',' ORDER BY at_us,cutoff)
FROM snapshots;

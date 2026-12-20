-- N:N content shares. Allocate integer cents by largest remainder with stable ties.
WITH items(id,cents,at_us) AS (VALUES ('x',101,9),('y',103,10)),
rules(id,party,weight,valid_from,valid_to) AS (VALUES
 ('x','a',50,0,10),('x','b',50,0,10),
 ('y','a',50,0,10),('y','b',50,0,10),
 ('y','a',25,10,20),('y','b',75,10,20)),
shares AS (
 SELECT id,party,cents,cents*weight/100 AS base,
 sum(weight) OVER (PARTITION BY id) AS total_weight,
 row_number() OVER (PARTITION BY id ORDER BY (cents*weight)%100 DESC,party) AS priority
 FROM items JOIN rules USING(id) WHERE at_us>=valid_from AND at_us<valid_to
),
allocated AS (
 SELECT *,base+CASE WHEN priority<=cents-sum(base) OVER(PARTITION BY id) THEN 1 ELSE 0 END AS part
 FROM shares
)
SELECT string_agg(concat_ws('/',id,party,total_weight,part),',' ORDER BY id,party)
FROM allocated;

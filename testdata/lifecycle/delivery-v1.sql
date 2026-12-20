CREATE TABLE deliveries(seq int PRIMARY KEY, id text, happened bigint);
INSERT INTO deliveries VALUES (1,'r',8);
CREATE VIEW request_facts AS
 SELECT 'P'::text AS project,id,min(happened) AS occurred,9::bigint AS available,
 true AS known,true AS failed FROM deliveries GROUP BY id;
CREATE TABLE progress(project_id text,window_start_us bigint,window_end_us bigint,available_at_us bigint,
 watermark_us bigint,required_partitions text[],ready_partitions text[]);
INSERT INTO progress VALUES ('P',0,10,10,10,'{a,b}','{a,b}');

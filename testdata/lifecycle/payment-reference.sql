-- Synthetic adaptation of gmall2024-realtime DwdTradeOrderPaySucDetail.
-- The upstream sink key is order_detail_id. The fixture adds arrival time
-- and a source sequence to model re-delivery and a later correction.
WITH payments(order_detail_id, order_id, split_payment_amount, occurred, available, seq) AS (VALUES
 ('d1','A','60.00',10,11,1), ('d1','A','60.00',10,11,1),
 ('d2','A','40.00',10,12,2), ('d2','A','35.00',10,30,3),
 ('d3','B','20.00',14,15,4)
), anchors(cutoff) AS (VALUES (20),(30)),
latest AS (
 SELECT DISTINCT ON (cutoff,order_detail_id) *
 FROM anchors JOIN payments ON available<=cutoff
 ORDER BY cutoff,order_detail_id,seq DESC
)
SELECT max(occurred), cutoff,
       concat_ws('/',cutoff,order_id,count(*),sum(split_payment_amount::numeric(18,2)))
FROM latest GROUP BY cutoff,order_id;

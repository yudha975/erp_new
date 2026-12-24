-- 0018_backfill_registration: heal clients whose marker missed the order.
--
-- The registration marker is copied onto the client when an order converts. Any order
-- marked as a registration afterwards (or existed before the marker was introduced)
-- therefore left the client record saying "no registration" while its order said the
-- opposite — and the client-level indicator reads the client record. This one-time
-- pass makes the two agree; new orders keep being carried at conversion.

UPDATE customers c
SET with_registration = true
WHERE c.with_registration = false
  AND EXISTS (
      SELECT 1 FROM sales_orders so
      WHERE so.customer_id = c.id
        AND so.with_registration
        AND so.status <> 'cancelled'
  );

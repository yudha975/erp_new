-- 0016_so_registration (down): back to the four payment types.

ALTER TABLE sales_orders DROP CONSTRAINT IF EXISTS sales_orders_payment_type_check;
UPDATE sales_orders SET payment_type = 'tunai' WHERE payment_type = 'none';
ALTER TABLE sales_orders ADD CONSTRAINT sales_orders_payment_type_check
    CHECK (payment_type IN ('dp', 'tunai', 'tempo', 'installment'));
ALTER TABLE sales_orders ALTER COLUMN payment_type SET DEFAULT 'tunai';

ALTER TABLE sales_orders DROP COLUMN IF EXISTS registration_fee;
ALTER TABLE sales_orders DROP COLUMN IF EXISTS with_registration;

DROP INDEX IF EXISTS customers_registration_idx;
ALTER TABLE customers DROP COLUMN IF EXISTS with_registration;

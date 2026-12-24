-- 0016_so_registration: registration marker and genuinely optional payments.
--
-- Client rule: some clients pay a registration fee up front and some pay nothing at
-- order time, so an order no longer has to declare a payment arrangement. The
-- registration marker travels with the client, so the customer record says which
-- kind of signup it was.
--
-- Additive by design: existing orders keep the payment type they already have.

-- 'none' = no upfront payment at all (previously an order had to pick one of four).
ALTER TABLE sales_orders DROP CONSTRAINT IF EXISTS sales_orders_payment_type_check;
ALTER TABLE sales_orders ADD CONSTRAINT sales_orders_payment_type_check
    CHECK (payment_type IN ('none', 'dp', 'tunai', 'tempo', 'installment'));
ALTER TABLE sales_orders ALTER COLUMN payment_type SET DEFAULT 'none';

-- Registration: the client pays a signup fee, or they do not.
ALTER TABLE sales_orders ADD COLUMN with_registration boolean NOT NULL DEFAULT false;
ALTER TABLE sales_orders ADD COLUMN registration_fee numeric(14, 2) NOT NULL DEFAULT 0
    CHECK (registration_fee >= 0);

-- The marker on the client itself. It is set from the order at conversion and can
-- also be edited by hand on the customer form.
ALTER TABLE customers ADD COLUMN with_registration boolean NOT NULL DEFAULT false;
CREATE INDEX customers_registration_idx ON customers (tenant_id, with_registration);

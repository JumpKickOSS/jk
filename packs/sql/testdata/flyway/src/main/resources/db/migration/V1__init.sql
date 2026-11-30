-- The shop's first schema.
CREATE TYPE order_status AS ENUM ('new', 'paid', 'shipped');

CREATE TABLE customers (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email      text NOT NULL UNIQUE,
    name       varchar(200),
    created_at timestamp with time zone NOT NULL DEFAULT now()
);

CREATE TABLE orders (
    id          bigserial PRIMARY KEY,
    customer_id bigint NOT NULL REFERENCES customers (id) ON DELETE CASCADE,
    status      order_status NOT NULL DEFAULT 'new',
    total       numeric(10, 2) CHECK (total >= 0),
    note        text
);

CREATE INDEX orders_customer_idx ON orders (customer_id);
COMMENT ON COLUMN orders.note IS 'free text from the customer';

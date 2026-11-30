CREATE TABLE items (
    order_id bigint NOT NULL,
    sku      text   NOT NULL,
    qty      integer NOT NULL DEFAULT 1,
    tags     text[],
    PRIMARY KEY (order_id, sku),
    CONSTRAINT items_order_fk FOREIGN KEY (order_id) REFERENCES orders
);

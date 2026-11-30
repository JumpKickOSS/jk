SELECT id, email FROM customers WHERE id = $1;
INSERT INTO orders (customer_id) VALUES ($1) RETURNING id;

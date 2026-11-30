CREATE OR REPLACE VIEW public.order_totals AS
    SELECT o.id, o.customer_id, sum(i.qty) AS items
    FROM public.orders o JOIN public.items i ON i.order_id = o.id
    GROUP BY o.id, o.customer_id;

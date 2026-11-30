--
-- PostgreSQL database dump
--
\restrict abc123

SET statement_timeout = 0;
SELECT pg_catalog.set_config('search_path', '', false);

CREATE TABLE public.products (
    id integer NOT NULL,
    title text,
    price money
);

CREATE SEQUENCE public.products_id_seq AS integer START WITH 1;
ALTER TABLE ONLY public.products ALTER COLUMN id SET DEFAULT nextval('public.products_id_seq'::regclass);
ALTER TABLE ONLY public.products ADD CONSTRAINT products_pkey PRIMARY KEY (id);

COPY public.products (id, title, price) FROM stdin;
1	Widget; large	$3.00
2	Gadget	$4.50
\.

CREATE RULE products_ins AS ON INSERT TO public.products DO INSTEAD NOTHING;
CREATE TABLE public.broken (id int,, oops);

\unrestrict abc123

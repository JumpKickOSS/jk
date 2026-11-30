ALTER TABLE users ALTER COLUMN login TYPE varchar(64), ADD CONSTRAINT users_login_key UNIQUE (login);
ALTER TABLE users RENAME TO accounts;

BEGIN;
CREATE TABLE sessions (
    token text PRIMARY KEY,
    user_id integer NOT NULL REFERENCES users ON DELETE CASCADE,
    expires timestamp(3) NOT NULL
);
CREATE FUNCTION sessions_live(at timestamp) RETURNS bigint
    LANGUAGE sql
    BEGIN ATOMIC
        SELECT count(*) FROM sessions WHERE expires > at;
        SELECT CASE WHEN true THEN 1 ELSE 0 END;
    END;
COMMIT;

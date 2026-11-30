/*
 * jkpg.c: the WebAssembly face of libpg_query that jk's SQL harness calls (packs/sql/pgwasm).
 *
 * Every answer is one buffer the caller frees with jk_free:
 *   u32 status   0 the call succeeded, 1 PostgreSQL's parser raised an error
 *   u32 value    parse: 0 on success, the error's 1-based cursor position (0 none);
 *                split: the number of statements
 *   u32 length   of the bytes that follow
 *   bytes        parse: the JSON parse tree, or the error message;
 *                split: per statement a u32 byte offset and a u32 byte length into the input
 * All integers little endian (WebAssembly's own order). Input is a NUL-terminated UTF-8 string
 * the caller wrote into memory from jk_alloc.
 */
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#include "pg_query.h"

#define EXPORT(name) __attribute__((export_name(#name)))

EXPORT(jk_alloc) void *jk_alloc(uint32_t n) { return malloc(n); }

EXPORT(jk_free) void jk_free(void *p) { free(p); }

/* PostgreSQL's version number the grammar is from (180001 for 18.1). */
EXPORT(jk_pg_version) uint32_t jk_pg_version(void) { return PG_VERSION_NUM; }

static uint8_t *answer(uint32_t status, uint32_t value, const void *data, uint32_t len)
{
	uint8_t *out = malloc(12 + (size_t) len);

	if (out == NULL)
		return NULL;
	memcpy(out, &status, 4);
	memcpy(out + 4, &value, 4);
	memcpy(out + 8, &len, 4);
	if (len > 0)
		memcpy(out + 12, data, len);
	return out;
}

static uint8_t *error_answer(PgQueryError *e)
{
	const char *msg = e->message ? e->message : "parse error";

	return answer(1, e->cursorpos > 0 ? (uint32_t) e->cursorpos : 0, msg, (uint32_t) strlen(msg));
}

EXPORT(jk_parse) uint8_t *jk_parse(const char *sql)
{
	PgQueryParseResult r = pg_query_parse(sql);
	uint8_t *out;

	if (r.error)
		out = error_answer(r.error);
	else
		out = answer(0, 0, r.parse_tree, r.parse_tree ? (uint32_t) strlen(r.parse_tree) : 0);
	pg_query_free_parse_result(r);
	return out;
}

EXPORT(jk_split) uint8_t *jk_split(const char *sql)
{
	PgQuerySplitResult r = pg_query_split_with_parser(sql);
	uint8_t *out;

	if (r.error)
		out = error_answer(r.error);
	else
	{
		uint32_t n = (uint32_t) r.n_stmts;
		uint32_t *pairs = malloc(8 * (size_t) (n ? n : 1));

		if (pairs == NULL)
			out = NULL;
		else
		{
			for (uint32_t i = 0; i < n; i++)
			{
				pairs[2 * i] = (uint32_t) r.stmts[i]->stmt_location;
				pairs[2 * i + 1] = (uint32_t) r.stmts[i]->stmt_len;
			}
			out = answer(0, n, pairs, 8 * n);
			free(pairs);
		}
	}
	pg_query_free_split_result(r);
	return out;
}

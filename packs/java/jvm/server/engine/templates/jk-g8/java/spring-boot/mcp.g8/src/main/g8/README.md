# $name$

Spring Boot MCP server — exposes `@Tool` methods to MCP clients (IDEs, agents, and similar)
over the WebMVC SSE transport. Scaffolded from the JumpKick `java/spring-boot/mcp` template —
Spring Boot and Spring AI (`"latest"`; first `jk lock` pins the current stables).

```bash
jk build
jk test
jk run       # MCP endpoint on :8080 (SSE at /sse, messages at /mcp/message)
```

Point an MCP client at it, e.g. in a client's config:

```json
{
  "mcpServers": {
    "$name$": { "url": "http://localhost:8080/sse" }
  }
}
```

Add tools by annotating methods with `@Tool` and registering the bean in `McpConfig`
(or exposing additional `ToolCallbackProvider`s). Resources/prompts follow the same
pattern via the Spring AI MCP server APIs.

## Tiers, guards, image

`jk test` is the fast tier; `jk test -s integration` (or `network`, `slow`, `bench`) runs the
tests tagged with that cost, and `jk test -g` runs the fast tier and `integration` together. `jk-guards.toml` holds the house rules — `jk guard explain` lists them,
and a failure's `Instead:` line says what to do. `jk image` builds an OCI image on a JRE base; `aot-cache = true` (`[java.image]` in
`jk.toml`) adds a startup cache for a faster start, which off Linux needs a container engine.

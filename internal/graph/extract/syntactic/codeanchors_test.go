package syntactic

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// anchorLines is a fragment's anchors and anchor mentions of kind, one line each: "defines GET
// /orders/{} 3:9 declared from=…" for a fact, "requests GET /orders/{} 3:9" for a route mention,
// "mentions NAME 3:9" for another.
func anchorLines(f *graph.Fragment, kind string) []string {
	var out []string
	for _, a := range f.Anchors {
		if a.Kind != kind {
			continue
		}
		line := fmt.Sprintf("%s %s %d:%d %s", a.Rel, a.Name, a.Span.Start.Line, a.Span.Start.Col, a.Grade)
		if a.From != "" {
			line += " from=" + short(a.From)
		}
		out = append(out, line)
	}
	for _, m := range f.Mentions {
		if m.Kind != graph.MentionAnchor || m.AnchorKind != kind {
			continue
		}
		verb := "mentions"
		if kind == graph.AnchorRoute {
			verb = "requests"
		}
		out = append(out, fmt.Sprintf("%s %s %d:%d", verb, m.Text, m.Span.Start.Line, m.Span.Start.Col))
	}
	if kind == graph.AnchorRoute {
		for _, r := range f.Requests {
			out = append(out, fmt.Sprintf("requests %s %d:%d via %s", r.Text, r.Span.Start.Line, r.Span.Start.Col, r.Scope))
		}
	}
	slices.Sort(out)
	return out
}

// clientLines is a fragment's client wrappers: "client <key> prefix=/api method=GET under=<key>".
func clientLines(f *graph.Fragment) []string {
	var out []string
	for _, m := range f.Mounts {
		if !m.Client {
			continue
		}
		line := fmt.Sprintf("client %s prefix=%s method=%s", m.Scope, m.Prefix, m.Method)
		if m.Under != "" {
			line += " under=" + m.Under
		}
		if m.Unknown {
			line += " unknown"
		}
		out = append(out, line)
	}
	slices.Sort(out)
	return out
}

// The environment variables TypeScript and JavaScript code reads and sets, by literal name: each
// form a declared anchor at the name, a ConfigService read an inferred mention. A computed name,
// a shadowed object, a look-alike and Vite's built-ins are not one.
func TestTSEnvAnchors(t *testing.T) {
	tests := []struct {
		name, path, src string
		want            []string
	}{
		{"member and subscript", "web/a.ts", "const a = process.env.API_URL;\nconst b = process.env['DB_URL'];\nconst c = process.env[\"X_Y\"];\n",
			[]string{"uses API_URL 1:23 declared from=a.", "uses DB_URL 2:24 declared from=b.", "uses X_Y 3:24 declared from=c."}},
		{"computed subscript", "web/a.ts", "const k = 'Z';\nconst a = process.env[k];\nconst b = process.env[`T`];\n", []string{"uses T 3:24 declared from=b."}},
		{"assignment defines", "web/a.js", "process.env.NODE_ENV = 'test';\nprocess.env['PORT'] = '1';\n",
			[]string{"defines NODE_ENV 1:13 declared", "defines PORT 2:14 declared"}},
		{"vite", "web/a.ts", "const u = import.meta.env.VITE_API;\nconst m = import.meta.env.MODE;\nconst d = import.meta.env.DEV;\n",
			[]string{"uses VITE_API 1:27 declared from=u."}},
		{"bun and deno", "web/a.ts", "const a = Bun.env.TOKEN;\nconst b = Deno.env.get('HOME_DIR');\nDeno.env.set('OUT_DIR', '/x');\n",
			[]string{"defines OUT_DIR 3:15 declared", "uses HOME_DIR 2:25 declared from=b.", "uses TOKEN 1:19 declared from=a."}},
		{"destructuring", "web/a.ts", "const { DB_HOST, DB_PORT: port, DB_USER = 'app', ...rest } = process.env;\n",
			[]string{"uses DB_HOST 1:9 declared", "uses DB_PORT 1:18 declared", "uses DB_USER 1:33 declared"}},
		{"destructuring in a function", "web/a.js", "function f() {\n  const { SECRET } = process.env;\n  return SECRET;\n}\n",
			[]string{"uses SECRET 2:11 declared from=f()."}},
		{"alias", "web/a.ts", "const env = process.env;\nexport const u = env.API_KEY;\n", []string{"uses API_KEY 2:22 declared from=u."}},
		{"config service", "web/a.ts", "class S {\n  constructor(private configService: ConfigService) {}\n  url() { return this.configService.get<string>('DATABASE_URL') + this.configService.get('db.host'); }\n}\n",
			[]string{"mentions DATABASE_URL 3:50"}},
		{"a parameter defaulting to the environment", "web/config.ts", "export function load(env: NodeJS.ProcessEnv = process.env) {\n  return env.SHOP_API_URL ?? env['SHOP_MODE'];\n}\n",
			[]string{"uses SHOP_API_URL 2:14 declared from=load().", "uses SHOP_MODE 2:35 declared from=load()."}},
		{"a parameter typed as the environment", "web/config.ts", "import type { ProcessEnv } from 'node:process';\nfunction a(env: NodeJS.ProcessEnv) { return env.A_URL; }\nconst b = (e: ProcessEnv) => e.B_URL;\nfunction c(env = process.env) { return env.C_URL; }\n",
			[]string{"uses A_URL 2:49 declared from=a().", "uses B_URL 3:32 declared from=b.", "uses C_URL 4:44 declared from=c()."}},
		{"a parameter destructuring the environment", "web/config.js", "function f({ D_URL, E_URL: e } = process.env) { return D_URL + e; }\n",
			[]string{"uses D_URL 1:14 declared from=f().", "uses E_URL 1:21 declared from=f()."}},
		{"a parameter of another type, beside one", "web/config.ts", "function a(env: NodeJS.ProcessEnv) { return env.A_URL; }\nfunction b(env: Settings) { return env.NOPE_URL; }\n",
			[]string{"uses A_URL 1:49 declared from=a()."}},
		{"names in strings, keys and patterns", "web/test/config.test.ts", "load({ SHOP_API_URL: 'http://x', 'SHOP_MODE': 'a' });\nthrow new Error(`SHOP_TIMEOUT_MS: ${v} is not a number`);\nassert.throws(f, /SHOP_TIMEOUT_MS/);\nconst m = 'USD';\nconst t = process.env.SHOP_REAL;\nconst u = process.env['SHOP_SUB'];\n",
			[]string{"mentions SHOP_API_URL 1:8", "mentions SHOP_MODE 1:35", "mentions SHOP_TIMEOUT_MS 2:18", "mentions SHOP_TIMEOUT_MS 3:19",
				"uses SHOP_REAL 5:23 declared from=t.", "uses SHOP_SUB 6:24 declared from=u."}},
		{"shadowed process", "web/b.js", "function f(process) { return process.env.NOPE; }\n", nil},
		{"shadowed Deno", "web/b.ts", "function f(Deno: any) { return Deno.env.get('NOPE'); }\n", nil},
		{"look-alike", "web/b.ts", "const a = config.env.NOPE;\nconst b = myprocess.env.NOPE;\n", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := anchorLines(extract(t, testOptions, tt.path, []byte(tt.src)), graph.AnchorEnv)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// The routes a TypeScript or JavaScript server declares and the routes its clients request.
func TestTSRouteAnchors(t *testing.T) {
	tests := []struct {
		name, path, src string
		want            []string
	}{
		{"express", "web/server.ts", "import express from 'express';\nconst app = express();\nconst api = express.Router();\napp.get('/orders/:id', (req, res) => res.send());\napi.post('/orders', create);\napp.all('/health', h);\napp.route('/carts/:id').get(show).delete(drop);\n",
			[]string{"defines * /health 6:10 declared", "defines DELETE /carts/{} 7:12 declared", "defines GET /carts/{} 7:12 declared",
				"defines GET /orders/{} 4:10 declared", "defines POST /orders 5:11 declared"}},
		{"express by require, router a parameter", "web/routes.js", "const { Router } = require('express');\nconst r = Router();\nr.put('/items/:sku', h);\nmodule.exports = function (app) { app.get('/ping', (q, s) => s.end()); };\n",
			[]string{"defines GET /ping 4:44 inferred", "defines PUT /items/{} 3:8 declared"}},
		{"koa router with prefix and a named route", "web/k.ts", "import Router from '@koa/router';\nconst router = new Router({ prefix: '/api' });\nrouter.get('user', '/users/:id', show);\nrouter.del('/users/:id', drop);\n",
			[]string{"defines DELETE /api/users/{} 4:13 declared", "defines GET /api/users/{} 3:21 declared"}},
		{"hono with basePath", "web/h.ts", "import { Hono } from 'hono';\nconst app = new Hono().basePath('/v1');\napp.get('/books/:id{[0-9]+}', (c) => c.json({}));\napp.on(['PUT', 'PATCH'], '/books/:id', h);\n",
			[]string{"defines GET /v1/books/{} 3:10 declared", "defines PATCH /v1/books/{} 4:27 declared", "defines PUT /v1/books/{} 4:27 declared"}},
		{"fastify", "web/f.ts", "import Fastify from 'fastify';\nconst fastify = Fastify();\nfastify.get('/a/*', async () => 1);\nfastify.route({ method: ['GET', 'HEAD'], url: '/b/:id', handler });\n",
			[]string{"defines GET /a/** 3:14 declared", "defines GET /b/{} 4:48 declared", "defines HEAD /b/{} 4:48 declared"}},
		{"a map's get is no route", "web/m.ts", "import express from 'express';\nconst m = new Map();\nm.get('/x');\ncache.get('/y', 1);\n", nil},
		{"no framework, no route", "web/n.ts", "app.get('/orders', (q, s) => s.end());\n", nil},
		{"nest", "web/orders.controller.ts", "import { Controller, Get, Post } from '@nestjs/common';\n@Controller('orders')\nexport class OrdersController {\n  @Get(':id')\n  one() {}\n  @Post()\n  create() {}\n  @Get(['a', 'b/:x'])\n  two() {}\n  helper() {}\n}\n",
			[]string{"defines GET /orders/a 8:10 declared from=OrdersController#two().", "defines GET /orders/b/{} 8:15 declared from=OrdersController#two().",
				"defines GET /orders/{} 4:9 declared from=OrdersController#one().", "defines POST /orders 6:4 declared from=OrdersController#create()."}},
		{"a Get decorator outside a controller", "web/x.ts", "class X {\n  @Get(':id')\n  one() {}\n}\n", nil},
		{"next app route", "web/app/api/orders/[id]/route.ts", "export async function GET(req: Request) {}\nexport const POST = async () => {};\nexport { handler as DELETE };\nexport function helper() {}\n",
			[]string{"defines DELETE /api/orders/{} 3:21 declared", "defines GET /api/orders/{} 1:23 declared from=GET().", "defines POST /api/orders/{} 2:14 declared from=POST."}},
		{"next app route in a group, catch-all", "web/src/app/(shop)/files/[...path]/route.js", "export function GET() {}\n",
			[]string{"defines GET /files/** 1:17 declared from=GET()."}},
		{"next pages api", "web/pages/api/users/index.ts", "export default function handler(req, res) {}\n",
			[]string{"defines * /api/users 1:1 declared"}},
		{"not a next route", "web/lib/route.ts", "export function GET() {}\n", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := anchorLines(extract(t, testOptions, tt.path, []byte(tt.src)), graph.AnchorRoute)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// The routes TypeScript and JavaScript clients request: inferred mentions, method and path.
func TestTSRouteRequests(t *testing.T) {
	tests := []struct {
		name, path, src string
		want            []string
	}{
		{"fetch", "web/c.ts", "fetch('/api/orders');\nfetch(`/api/orders/${id}?full=1`, { method: 'DELETE' });\nfetch('/api/carts', opts);\nfetch(BASE + '/api/items/' + id, { headers });\n",
			[]string{"requests * /api/carts 3:7", "requests DELETE /api/orders/{} 2:7", "requests GET /api/items/{} 4:7", "requests GET /api/orders 1:7"}},
		{"fetch with a host and a const", "web/c.ts", "const ORDERS = '/api/orders';\nfetch('https://shop.example.com/api/users/1');\nfetch(`${ORDERS}/${id}`);\nfetch(ORDERS + '/new', { method: 'post' });\n",
			[]string{"requests GET /api/orders/{} 3:7", "requests GET /api/users/1 2:7", "requests POST /api/orders/new 4:7"}},
		// A base held in a const that is a scheme and host (a loopback with a computed port).
		{"fetch to a base const of a host", "web/auth.ts", "async function send(port: string) {\n  const address = `http://localhost:${port}`;\n  await fetch(`${address}/token`, { method: 'POST' });\n}\n",
			[]string{"requests POST /token 3:15"}},
		{"computed or relative", "web/c.ts", "fetch(url);\nfetch(`${a}${b}`);\nfetch('orders');\nfetch(`/${x}`);\n", nil},
		{"shadowed fetch", "web/c.ts", "function f(fetch) { fetch('/api/x'); }\n", nil},
		{"axios", "web/c.ts", "import axios from 'axios';\naxios.get('/api/orders');\naxios.post(`/api/orders/${id}/pay`, body);\naxios({ method: 'put', url: '/api/carts/1' });\naxios('/api/ping');\n",
			[]string{"requests GET /api/orders 2:11", "requests GET /api/ping 5:7", "requests POST /api/orders/{}/pay 3:12", "requests PUT /api/carts/1 4:29"}},
		{"a server calling another with axios", "web/proxy.ts", "import express from 'express';\nimport axios from 'axios';\nconst app = express();\napp.get('/proxy', async (q, s) => s.send(await axios.get('/api/stock', cfg)));\n",
			[]string{"defines GET /proxy 4:10 declared", "requests GET /api/stock 4:58"}},
		{"axios instance with a base", "web/c.ts", "import axios from 'axios';\nconst api = axios.create({ baseURL: 'https://shop.example.com/api' });\napi.get(`/orders/${id}`);\napi.request({ url: '/carts', method: 'PATCH' });\n",
			[]string{"requests GET /api/orders/{} 3:9", "requests PATCH /api/carts 4:20"}},
		{"ky", "web/c.ts", "import ky from 'ky';\nconst api = ky.create({ prefixUrl: '/api' });\nky.get('/api/a');\napi.post('orders');\nky('/api/b', { method: 'head' });\n",
			[]string{"requests GET /api/a 3:8", "requests HEAD /api/b 5:4", "requests POST /api/orders 4:10"}},
		{"angular http client", "web/c.service.ts", "import { HttpClient } from '@angular/common/http';\nexport class S {\n  constructor(private http: HttpClient) {}\n  load(id: string) { return this.http.get<Order>(`/api/orders/${id}`); }\n}\n",
			[]string{"requests GET /api/orders/{} 4:50"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := extract(t, testOptions, tt.path, []byte(tt.src))
			var got []string
			for _, l := range anchorLines(f, graph.AnchorRoute) {
				got = append(got, l)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// The routes a Go server declares, by its router's calls.
func TestGoRouteAnchors(t *testing.T) {
	head := func(imports ...string) string {
		return "package p\n\nimport (\n\t\"" + strings.Join(imports, "\"\n\t\"") + "\"\n)\n\n"
	}
	tests := []struct {
		name, src string
		want      []string
	}{
		{"net/http", head("net/http") + "func Routes(mux *http.ServeMux) {\n\tmux.HandleFunc(\"GET /orders/{id}\", show)\n\thttp.Handle(\"/static/\", files)\n\tmux.HandleFunc(\"POST example.com/orders/{$}\", create)\n\tmux.Handle(\"/files/{path...}\", h)\n\tmux.HandleFunc(pattern, h)\n}\n",
			[]string{"defines * /files/** 11:14 declared from=Routes().", "defines * /static/** 9:15 declared from=Routes().",
				"defines GET /orders/{} 8:18 declared from=Routes().", "defines POST /orders 10:18 declared from=Routes()."}},
		{"gin with a group", head("github.com/gin-gonic/gin") + "func Routes(r *gin.Engine) {\n\tv1 := r.Group(\"/v1\")\n\tv1.GET(\"/orders/:id\", show)\n\tr.Any(\"/ping\", ping)\n\tr.Handle(\"PATCH\", \"/carts/*rest\", h)\n}\n",
			[]string{"defines * /ping 10:9 declared from=Routes().", "defines GET /v1/orders/{} 9:10 declared from=Routes().", "defines PATCH /carts/** 11:21 declared from=Routes()."}},
		{"chi with a Route closure", head("github.com/go-chi/chi/v5") + "func Routes(r chi.Router) {\n\tr.Route(\"/orders\", func(r chi.Router) {\n\t\tr.Get(\"/{id}\", show)\n\t\tr.Method(\"DELETE\", \"/{id}\", drop)\n\t})\n\tr.Post(\"/carts\", create)\n}\n",
			[]string{"defines DELETE /orders/{} 10:23 declared from=Routes().", "defines GET /orders/{} 9:10 declared from=Routes().", "defines POST /carts 12:10 declared from=Routes()."}},
		{"gorilla with methods and a subrouter", head("github.com/gorilla/mux", "net/http") + "func Routes(r *mux.Router) {\n\tapi := r.PathPrefix(\"/api\").Subrouter()\n\tapi.HandleFunc(\"/orders/{id:[0-9]+}\", show).Methods(\"GET\", \"HEAD\")\n\tr.HandleFunc(\"/health\", h)\n}\n",
			[]string{"defines * /health 11:16 declared from=Routes().", "defines GET /api/orders/{} 10:18 declared from=Routes().", "defines HEAD /api/orders/{} 10:18 declared from=Routes()."}},
		{"echo and fiber", head("github.com/labstack/echo/v4", "github.com/gofiber/fiber/v2") + "func Routes(e *echo.Echo, app *fiber.App) {\n\te.POST(\"/users\", create)\n\tapp.Get(\"/users/:id\", show)\n}\n",
			[]string{"defines GET /users/{} 10:11 declared from=Routes().", "defines POST /users 9:10 declared from=Routes()."}},
		// A group follows lexical scope: repo redeclared in a nested block (Woodpecker's
		// server/router/api.go) is another group, Group("") its receiver's prefix, and the outer
		// repo is itself again after the block.
		{"a group shadowed in a nested block", head("github.com/gin-gonic/gin") + `func Routes(e *gin.RouterGroup) {
	api := e.Group("/api")
	{
		repo := api.Group("/repos")
		{
			repo.GET("", list)
			base := repo.Group("/:repo_id")
			{
				repo := base.Group("")
				{
					repo.GET("/cron", crons)
				}
			}
			repo.POST("/repair", repair)
		}
	}
}
`, []string{"defines GET /api/repos 12:14 declared from=Routes().", "defines GET /api/repos/{}/cron 17:16 declared from=Routes().",
			"defines POST /api/repos/repair 20:15 declared from=Routes()."}},
		// Look-alikes: a closure's parameter and a local of a nested block named as a group are not
		// the group.
		{"a parameter or a local shadowing a group", head("github.com/gin-gonic/gin") + `func Routes(r *gin.Engine, debug bool) {
	v1 := r.Group("/v1")
	register := func(v1 *gin.RouterGroup) { v1.GET("/x", h) }
	register(r.Group("/v2"))
	if debug {
		v1 := other()
		v1.GET("/z", h)
	}
	v1.GET("/y", h)
}
`, []string{"defines GET /v1/y 15:10 declared from=Routes().", "defines GET /x 9:50 declared from=Routes().", "defines GET /z 13:11 declared from=Routes()."}},
		// Calls of another file's methods with a path: requests only if a client wrapper resolves them.
		{"no router imported", head("strings") + "func f(m M) {\n\tm.Get(\"/x\", 1)\n\tm.HandleFunc(\"/y\", h)\n}\n",
			[]string{"requests * /x 8:8 via go:example.com/m/p.M.Get#0", "requests * /y 9:15 via go:example.com/m/p.M.HandleFunc#0"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := anchorLines(extract(t, testOptions, "p/routes.go", []byte(tt.src)), graph.AnchorRoute)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// The path helpers every walker's routes go through.
func TestRoutePaths(t *testing.T) {
	for _, tt := range []struct{ method, prefix, path, want string }{
		{"GET", "", "/orders/:id", "GET /orders/{}"},
		{"GET", "/api/", "/orders/:id?", "GET /api/orders/{}"},
		{"GET", "", "/a/:id(\\d+)/b", "GET /a/{}/b"},
		{"*", "", "/files/{rest...}", "* /files/**"},
		{"GET", "", "/x/{$}", "GET /x"},
		{"GET", "", "/", "GET /"},
		{"GET", "", "orders", ""},
		{"GET", "", "/a b", ""},
	} {
		if got := serverRoute(tt.method, tt.prefix, tt.path); got != tt.want {
			t.Errorf("serverRoute(%q, %q, %q) = %q, want %q", tt.method, tt.prefix, tt.path, got, tt.want)
		}
	}
	for _, tt := range []struct{ url, want string }{
		{"/api/orders", "/api/orders"},
		{"/api/orders/" + hole + "?x=1", "/api/orders/{}"},
		{hole + "/api/orders", "/api/orders"},
		{hole + hole + "/x", "/x"},
		{"https://h.example.com:8080/api/x#top", "/api/x"},
		{"//cdn.example.com/a", "/a"},
		{"https://" + hole + "/a", "/a"},
		{"https://h" + hole + ".example.com", ""},
		{hole + "orders", ""},
		{"orders/1", ""},
		{"/" + hole, ""},
		{hole, ""},
		{"/api/fs" + hole, "/api/fs"},
		{"/api/orders-" + hole + "/x", "/api/{}/x"},
	} {
		if got := clientPath(tt.url); got != tt.want {
			t.Errorf("clientPath(%q) = %q, want %q", strings.ReplaceAll(tt.url, hole, "<hole>"), got, tt.want)
		}
	}
}

// The routes a Java server declares: Spring, JAX-RS and Micronaut annotations, the class's
// mapping joined to the method's; Helidon, Javalin, Vert.x and Spring's functional router calls.
// Declared when the file imports the framework, inferred when only the name says so.
func TestJavaRouteAnchors(t *testing.T) {
	tests := []struct {
		name, src string
		want      []string
	}{
		{"spring", "package com.acme;\nimport org.springframework.web.bind.annotation.*;\n@RestController\n@RequestMapping(\"/api/orders\")\nclass Orders {\n  @GetMapping(\"/{id}\") String one() { return \"\"; }\n  @PostMapping Order create() { return null; }\n  @RequestMapping(value = {\"/a\", \"b/{x:\\\\d+}\"}, method = {RequestMethod.PUT, RequestMethod.PATCH}) void two() {}\n  @DeleteMapping(path = BY_ID) void drop() {}\n  @GetMapping(\"/files/**\") void files() {}\n  @GetMapping(\"/raw/{*path}\") void raw() {}\n  void helper() {}\n  static final String BY_ID = \"/\" + \"{id}\";\n}\n",
			[]string{"defines DELETE /api/orders/{} 9:25 declared from=Orders#drop().", "defines GET /api/orders/files/** 10:16 declared from=Orders#files().",
				"defines GET /api/orders/raw/** 11:16 declared from=Orders#raw().",
				"defines GET /api/orders/{} 6:16 declared from=Orders#one().", "defines PATCH /api/orders/a 8:29 declared from=Orders#two().",
				"defines PATCH /api/orders/b/{} 8:34 declared from=Orders#two().", "defines POST /api/orders 7:4 declared from=Orders#create().",
				"defines PUT /api/orders/a 8:29 declared from=Orders#two().", "defines PUT /api/orders/b/{} 8:34 declared from=Orders#two()."}},
		{"spring class methods, any method, no import", "package com.acme;\n@RequestMapping(path = \"carts\", method = RequestMethod.GET)\ninterface CartsApi {\n  @RequestMapping(\"/{id}\") Cart one();\n  @RequestMapping(\"/x\") @ResponseBody Cart x();\n}\n@Controller\nclass Home { @RequestMapping(\"/\") String home() { return \"\"; } }\n",
			[]string{"defines * / 8:31 inferred from=Home#home().", "defines GET /carts/x 5:20 inferred from=CartsApi#x().", "defines GET /carts/{} 4:20 inferred from=CartsApi#one()."}},
		{"jax-rs", "package com.acme;\nimport jakarta.ws.rs.GET;\nimport jakarta.ws.rs.POST;\nimport jakarta.ws.rs.Path;\n@Path(\"/orders\")\npublic class OrderResource {\n  @GET @Path(\"{id: [0-9]+}\") public String one() { return \"\"; }\n  @POST public void create() {}\n  @Path(\"items\") public Items items() { return null; }\n}\n@javax.ws.rs.Path(\"ping\")\nclass Ping { @javax.ws.rs.GET String ping() { return \"\"; } }\nclass NoPath { @GET String x() { return \"\"; } }\n",
			[]string{"defines GET /orders/{} 7:15 declared from=OrderResource#one().", "defines GET /ping 12:15 declared from=Ping#ping().", "defines POST /orders 8:4 declared from=OrderResource#create()."}},
		{"micronaut", "package com.acme;\nimport io.micronaut.http.annotation.*;\n@Controller(\"/books\")\nclass Books {\n  @Get(\"/{isbn}\") Book one() { return null; }\n  @Get(uri = \"/list{?max,offset}\") List list() { return null; }\n  @Post Book add() { return null; }\n  @Get(uris = {\"/a\", \"/b\"}) void ab() {}\n}\nclass NotAController { @Get(\"/x\") void x() {} }\n",
			[]string{"defines GET /books/a 8:17 declared from=Books#ab().", "defines GET /books/b 8:23 declared from=Books#ab().", "defines GET /books/list 6:15 declared from=Books#list().",
				"defines GET /books/{} 5:9 declared from=Books#one().", "defines POST /books 7:4 declared from=Books#add()."}},
		{"spring stereotype controller is no prefix", "package com.acme;\nimport org.springframework.stereotype.Controller;\nimport org.springframework.web.bind.annotation.GetMapping;\n@Controller(\"homeController\")\nclass Home { @GetMapping(\"/home\") String home() { return \"\"; } }\n",
			[]string{"defines GET /home 5:27 declared from=Home#home()."}},
		{"helidon", "package com.acme;\nimport io.helidon.webserver.http.HttpRouting;\nimport io.helidon.webserver.http.HttpRules;\nclass Main {\n  static void routing(HttpRouting.Builder routing) {\n    routing.get(\"/greet/{name}\", Main::greet).post(\"/greet\", Main::set).any(\"/health\", h);\n    routing.register(\"/shop\", rules -> rules.get(\"/items\", h));\n  }\n  void rules(HttpRules rules, java.util.Map<String, String> m) { rules.delete(\"/x\", h); m.get(\"/y\"); }\n}\n",
			[]string{"defines * /health 6:78 declared from=Main#routing().", "defines DELETE /x 9:80 declared from=Main#rules().", "defines GET /greet/{} 6:18 declared from=Main#routing().",
				"defines GET /shop/items 7:51 declared from=Main#routing().", "defines POST /greet 6:53 declared from=Main#routing()."}},
		{"javalin", "package com.acme;\nimport io.javalin.Javalin;\nimport static io.javalin.apibuilder.ApiBuilder.*;\nclass App {\n  void main() {\n    Javalin app = Javalin.create();\n    app.get(\"/users/{id}\", ctx -> {});\n    Javalin.create(c -> c.router.apiBuilder(() -> {\n      path(\"/api\", () -> { get(ctx -> {}); post(\"/items/<rest>\", h); });\n    }));\n    var v = Javalin.create();\n    v.patch(\"/p\", h);\n    v.GET(\"/q\", h);\n  }\n}\n",
			[]string{"defines GET /api 9:28 declared from=App#main().", "defines GET /users/{} 7:14 declared from=App#main().", "defines PATCH /p 12:14 inferred from=App#main().",
				"defines POST /api/items/{} 9:50 declared from=App#main()."}},
		{"vert.x", "package com.acme;\nimport io.vertx.ext.web.Router;\nimport io.vertx.core.http.HttpMethod;\nclass V {\n  void start(Router router) {\n    router.get(\"/a/:id\").handler(h);\n    router.route(\"/static/*\").handler(h);\n    router.route(HttpMethod.PUT, \"/b\").handler(h);\n  }\n}\n",
			[]string{"defines * /static/** 7:19 declared from=V#start().", "defines GET /a/{} 6:17 declared from=V#start().", "defines PUT /b 8:35 declared from=V#start()."}},
		{"spring functional", "package com.acme;\nimport static org.springframework.web.reactive.function.server.RequestPredicates.*;\nimport static org.springframework.web.reactive.function.server.RouterFunctions.*;\nclass R {\n  RouterFunction<?> routes() {\n    return route().path(\"/api\", b -> b.GET(\"/orders/{id}\", h).POST(\"/orders\", h)).build()\n      .and(route(GET(\"/ping\").and(accept(JSON)), h))\n      .and(nest(path(\"/v2\"), route(DELETE(\"/x\"), h)));\n  }\n}\n",
			[]string{"defines DELETE /v2/x 8:44 declared from=R#routes().", "defines GET /api/orders/{} 6:45 declared from=R#routes().", "defines GET /ping 7:23 declared from=R#routes().",
				"defines POST /api/orders 6:69 declared from=R#routes()."}},
		{"no framework, no route", "package com.acme;\nclass M { void f(java.util.Map<String, Object> m) { m.get(\"/x\"); app.get(\"/y\", h); route(GET(\"/z\"), h); } }\n", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := anchorLines(extract(t, testOptions, "src/main/java/com/acme/X.java", []byte(tt.src)), graph.AnchorRoute)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// The routes Go clients request: net/http's functions and a client's methods, NewRequest, resty's
// request chains with a client's base.
func TestGoRouteRequests(t *testing.T) {
	head := func(imports ...string) string {
		return "package p\n\nimport (\n\t\"" + strings.Join(imports, "\"\n\t\"") + "\"\n)\n\n"
	}
	tests := []struct {
		name, src string
		want      []string
	}{
		{"net/http", head("fmt", "net/http") + "const orders = \"/api/orders\"\n\nfunc F(base, id string, c *http.Client) {\n\thttp.Get(base + \"/api/orders/\" + id)\n\thttp.Post(base+orders, \"application/json\", nil)\n\thttp.NewRequest(http.MethodDelete, fmt.Sprintf(\"%s/api/orders/%d?x=1\", base, 7), nil)\n\thttp.NewRequestWithContext(ctx, \"PATCH\", orders+\"/\"+id, nil)\n\tc.Get(\"https://shop.example.com/api/carts\")\n\thttp.NewRequest(m, \"/api/any\", nil)\n}\n",
			[]string{"requests * /api/any 16:21", "requests DELETE /api/orders/{} 13:37", "requests GET /api/carts 15:8", "requests GET /api/orders/{} 11:11",
				"requests PATCH /api/orders/{} 14:43", "requests POST /api/orders 12:12"}},
		{"resty", head("github.com/go-resty/resty/v2") + "func F(id string) {\n\tc := resty.New().SetBaseURL(\"https://shop.example.com/api\")\n\tc.R().SetBody(1).Post(\"/orders\")\n\tc.R().Get(\"/orders/\" + id)\n\tresty.New().R().Execute(\"PUT\", \"/api/carts\")\n}\n",
			[]string{"requests GET /api/orders/{} 10:12", "requests POST /api/orders 9:24", "requests PUT /api/carts 11:33"}},
		{"not requests", head("net/http", "github.com/gofiber/fiber/v2") + "func F(r *http.Request, app *fiber.App, m M) {\n\tr.Header.Get(\"X-Id\")\n\tapp.Post(\"/a\", h1, h2)\n\tm.NewRequest(\"GET\", \"/b\", nil)\n\thttp.Get(url)\n\tm.Get(\"/c\", 1)\n}\n",
			// m's methods are another file's: requests only if a client wrapper resolves them.
			[]string{"defines GET /c 13:9 declared from=F().", "defines POST /a 10:12 declared from=F().",
				"requests * /c 13:8 via go:example.com/m/p.M.Get#0", "requests GET /b 11:22 via go:example.com/m/p.M.NewRequest#1"}},
		{"no client imported", head("strings") + "func F(c C) {\n\tc.Get(\"/x\")\n\tc.R().Get(\"/y\")\n}\n",
			[]string{"requests * /x 8:8 via go:example.com/m/p.C.Get#0"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := anchorLines(extract(t, testOptions, "p/client.go", []byte(tt.src)), graph.AnchorRoute)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// The routes Java clients request: java.net.http, RestTemplate, WebClient and RestClient calls,
// and the declarative clients (Feign, Spring's HTTP interfaces, Micronaut's and MicroProfile's).
func TestJavaRouteRequests(t *testing.T) {
	tests := []struct {
		name, src string
		want      []string
	}{
		{"java.net.http", "package com.acme;\nimport java.net.URI;\nimport java.net.http.HttpRequest;\nclass C {\n  void f(String base, String id) {\n    HttpRequest.newBuilder(URI.create(base + \"/api/orders\")).POST(body).build();\n    HttpRequest.newBuilder().uri(URI.create(String.format(\"%s/api/orders/%s\", base, id))).build();\n    HttpRequest.newBuilder().uri(new URI(\"https://shop.example.com/api/carts\")).method(\"PATCH\", body).build();\n  }\n}\n",
			[]string{"requests GET /api/orders/{} 7:34", "requests PATCH /api/carts 8:34", "requests POST /api/orders 6:28"}},
		{"rest template", "package com.acme;\nimport org.springframework.web.client.RestTemplate;\nclass C {\n  RestTemplate rest;\n  void f() {\n    rest.getForObject(\"/api/orders/{id}\", Order.class, 1);\n    rest.postForEntity(BASE + \"/api/orders\", o, Order.class);\n    rest.exchange(\"/api/carts/{id}\", HttpMethod.PUT, e, Cart.class, 2);\n    rest.delete(\"/api/carts/\" + id);\n    rest.exchange(requestEntity, Cart.class);\n  }\n  static final String BASE = \"http://localhost:8080\";\n}\n",
			[]string{"requests DELETE /api/carts/{} 9:17", "requests GET /api/orders/{} 6:23", "requests POST /api/orders 7:24", "requests PUT /api/carts/{} 8:19"}},
		{"web client and rest client", "package com.acme;\nimport org.springframework.web.reactive.function.client.WebClient;\nclass C {\n  private final WebClient web = WebClient.builder().baseUrl(\"http://shop/api\").build();\n  void f() {\n    web.get().uri(\"/orders/{id}\", 1).retrieve();\n    web.post().uri(\"/orders\").bodyValue(o).retrieve();\n    web.method(HttpMethod.PATCH).uri(\"/carts\").retrieve();\n    other.get().uri(\"/api/x\").retrieve();\n    web.get().uri(b -> b.path(\"/y\").build()).retrieve();\n  }\n}\n",
			[]string{"requests GET /api/orders/{} 6:19", "requests GET /api/x 9:21", "requests PATCH /api/carts 8:38", "requests POST /api/orders 7:20"}},
		{"feign", "package com.acme;\nimport org.springframework.cloud.openfeign.FeignClient;\nimport org.springframework.web.bind.annotation.*;\n@FeignClient(name = \"orders\", path = \"/api\")\ninterface OrdersClient {\n  @GetMapping(\"/orders/{id}\") Order one(@PathVariable String id);\n  @PostMapping(\"/orders\") Order create(Order o);\n}\n",
			[]string{"requests GET /api/orders/{} 6:16", "requests POST /api/orders 7:17"}},
		{"openfeign request line", "package com.acme;\nimport feign.RequestLine;\ninterface Carts {\n  @RequestLine(\"GET /api/carts/{id}?full={full}\") Cart one(String id);\n  @RequestLine(\"DELETE /api/carts/items?all=true\") void clear();\n  @RequestLine(\"GET /{id}\") Cart any(String id);\n}\n",
			[]string{"requests DELETE /api/carts/items 5:17", "requests GET /api/carts/{} 4:17"}},
		{"a router's delete beside a rest template", "package com.acme;\nimport io.javalin.Javalin;\nimport org.springframework.web.client.RestTemplate;\nclass C {\n  void f(Javalin app, RestTemplate rest) {\n    app.delete(\"/api/x\", h);\n    rest.getForObject(\"/api/y\", T.class);\n  }\n}\n",
			[]string{"defines DELETE /api/x 6:17 declared from=C#f().", "requests GET /api/y 7:23"}},
		{"http interface", "package com.acme;\nimport org.springframework.web.service.annotation.*;\n@HttpExchange(\"/api/orders\")\ninterface Orders {\n  @GetExchange(\"/{id}\") Order one(String id);\n  @PostExchange Order create(Order o);\n  @HttpExchange(url = \"/x\", method = \"PUT\") void x();\n}\n",
			[]string{"requests GET /api/orders/{} 5:17", "requests POST /api/orders 6:4", "requests PUT /api/orders/x 7:24"}},
		{"micronaut client", "package com.acme;\nimport io.micronaut.http.annotation.*;\nimport io.micronaut.http.client.annotation.Client;\n@Client(\"/api/books\")\ninterface Books {\n  @Get(\"/{isbn}\") Book one(String isbn);\n}\n",
			[]string{"requests GET /api/books/{} 6:9"}},
		{"microprofile rest client", "package com.acme;\nimport jakarta.ws.rs.*;\nimport org.eclipse.microprofile.rest.client.inject.RegisterRestClient;\n@RegisterRestClient(baseUri = \"http://shop/api\")\n@Path(\"/orders\")\ninterface Orders {\n  @GET @Path(\"{id}\") Order one(String id);\n}\n",
			[]string{"requests GET /api/orders/{} 7:15"}},
		{"no client imported", "package com.acme;\nclass C { void f() { rest.getForObject(\"/api/x\", T.class); web.get().uri(\"/api/y\"); } }\n", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := anchorLines(extract(t, testOptions, "src/main/java/com/acme/C.java", []byte(tt.src)), graph.AnchorRoute)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// A type checker's facts supersede a code file's parse unless it names a package whose forms give
// anchors no type checker reports; TypeScript and JavaScript are always read.
func TestSupersedes(t *testing.T) {
	x := func(p string) graph.Extractor { return extractorFor(t, testOptions, p) }
	for _, tt := range []struct {
		path, src string
		want      bool
	}{
		{"src/main/java/p/A.java", "package p;\nclass A { void run() {} }\n", true},
		{"src/main/java/p/C.java", "package p;\nimport org.springframework.web.bind.annotation.GetMapping;\nclass C {}\n", false},
		{"src/main/java/p/D.java", "package p;\nimport jakarta.ws.rs.*;\nclass D {}\n", false},
		{"src/main/java/p/E.java", "package p;\nimport java.net.http.HttpClient;\nclass E {}\n", false},
		{"p/a.go", "package p\n\nimport \"strings\"\n", true},
		{"p/b.go", "package p\n\nimport \"net/http\"\n", false},
		{"p/c.go", "package p\n\nimport (\n\t\"os\"\n)\n", false},
		{"p/d.go", "package p\n\nimport \"github.com/go-chi/chi/v5\"\n", false},
		{"p/e_test.go", "package p\n\nimport \"testing\"\n\nfunc TestE(t *testing.T) { t.Setenv(\"A_B\", \"1\") }\n", false},
		{"p/f_test.go", "package p\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) {}\n", true},
		// a path a client wrapper of another file may be called with
		{"p/g.go", "package p\n\nimport \"example.com/m/api\"\n\nfunc G() { api.Get(\"/orders\") }\n", false},
		// a Sprintf format of a path behind a base address
		{"p/h.go", "package p\n\nconst pathRepo = \"%s/api/repos/%d\"\n", false},
		// a request written as text (routetext.go)
		{"p/i_test.go", "package p\n\nvar fake = map[string]int{\"GET http://x.test/api/orders\": 200}\n", false},
		{"web/a.ts", "export const x = 1;\n", false},
	} {
		if got := Supersedes(x(tt.path), []byte(tt.src)); got != tt.want {
			t.Errorf("Supersedes(%s) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

// A Go client that wraps its requests: a function or method whose parameter is the URL (or its
// path, under a prefix) of the request it makes, through other wrappers of the file; a call of it
// with a path is a request of that path. A wrapper's URL from a local variable, + and
// url.JoinPath. A call of a wrapper another file or package of the module defines is a request
// through it (via its key), resolved by the mount table; the file's wrappers are client mounts.
func TestGoClientWrappers(t *testing.T) {
	head := func(imports ...string) string {
		return "package p\n\nimport (\n\t\"" + strings.Join(imports, "\"\n\t\"") + "\"\n)\n\n"
	}
	tests := []struct {
		name, src      string
		want, wrappers []string
	}{
		{"a function wrapping the request", head("net/http", "os") + `func run(c *http.Client, id string, m string) {
	base := os.Getenv("SHOP_API_URL")
	call(c, http.MethodGet, base+"/api/orders", nil)
	call(c, http.MethodPost, base+"/api/orders/"+id+"/cancel", nil)
	call(c, m, base+"/api/x", nil)
	call(c, "GET", "relative", nil)
}

func call(client *http.Client, method, url string, into any) error {
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		return err
	}
	_, err = client.Do(req)
	return err
}
`, []string{"requests * /api/x 12:13", "requests GET /api/orders 10:26", "requests POST /api/orders/{}/cancel 11:27"},
			[]string{"client go:example.com/m/p.call#2 prefix= method="}},
		{"methods of a client, one calling another", head("net/http") + `type Client struct{ base string }

func (c *Client) get(path string) error { return c.do(http.MethodGet, path) }

func (c *Client) put(path string) error { return c.do("PUT", path) }

func (c *Client) do(method, path string) error {
	_, err := http.NewRequest(method, c.base+"/api"+path, nil)
	return err
}

func (c *Client) Items() error { return c.get("/items") }

func stock(c *Client, sku string) error { return c.put("/items/" + sku + "/stock") }
`, []string{"requests GET /api/items 18:47", "requests PUT /api/items/{}/stock 20:56"},
			[]string{"client go:example.com/m/p.Client.do#1 prefix=/api method=", "client go:example.com/m/p.Client.get#0 prefix=/api method=GET",
				"client go:example.com/m/p.Client.put#0 prefix=/api method=PUT"}},
		{"a URL in a variable and url.JoinPath", head("net/http", "net/url", "strings") + `func F(base, id string) {
	u := base + "/api/orders/" + id
	http.NewRequest(http.MethodDelete, u, nil)
	v, _ := url.JoinPath(base, "api", "items", id)
	http.Get(v)
	w := "/api/carts"
	w = base
	http.Get(w)
	x := "/api/stock"
	x = strings.ToLower(id)
	http.Get(x)
}
`, []string{"requests DELETE /api/orders/{} 11:37", "requests GET /api/items/{} 13:11"},
			// F's id, and its base, end the URLs too: a caller's path would be requested.
			[]string{"client go:example.com/m/p.F#0 prefix= method=GET", "client go:example.com/m/p.F#1 prefix=/api/items method=GET",
				"client go:example.com/m/p.F#1 prefix=/api/orders method=DELETE"}},
		{"a wrapper of another file or package", head("context", "fmt", "example.com/m/inv", "strings") + `func F(ctx context.Context, c *Client, base string) {
	inv.Get(ctx, base+"/api/items")
	send(http.MethodPost, "/api/items")
	c.get("/api/carts/1")
	strings.Split("/a/b", "/")
	fmt.Println("/x/y")
	_ = append([]string{}, "/z")
	inv.Get(ctx, "relative")
}
`, []string{"requests * /api/carts/1 13:8 via go:example.com/m/p.Client.get#0", "requests * /api/items 11:15 via go:example.com/m/inv.Get#1",
			"requests POST /api/items 12:24 via go:example.com/m/p.send#1"}, nil},
		{"a wrapper handing on to another file's", head("context", "example.com/m/inv") + `func Items(ctx context.Context, path string) error { return inv.Get(ctx, "/api"+path) }

// A string passed on as it is to another file's function is not a path put under a prefix.
func Name(ctx context.Context, key string) error { return inv.Get(ctx, key) }
`, nil, []string{"client go:example.com/m/p.Items#1 prefix=/api method= under=go:example.com/m/inv.Get#1"}},
		// Woodpecker's Go SDK: path constants are Sprintf formats whose leading %s is the base
		// address; get hands its URL to do, do to open, which parses it and requests its String().
		{"a Sprintf of a path constant through helpers", head("fmt", "net/http", "net/url") + `const (
	pathRepo  = "%s/api/repos/%d"
	pathCrons = "%s/api/repos/%d/cron"
	notAPath  = "%s-%d"
)

type client struct{ addr string; client *http.Client }

func (c *client) Repo(id int64) error {
	uri := fmt.Sprintf(pathRepo, c.addr, id)
	return c.get(uri, nil)
}

func (c *client) CronCreate(id int64) error {
	uri, _ := url.Parse(fmt.Sprintf(pathCrons, c.addr, id))
	return c.post(uri.String(), nil)
}

func (c *client) Name(id int64) error { return c.get(fmt.Sprintf(notAPath, c.addr, id), nil) }

func (c *client) get(rawURL string, out any) error { return c.do(rawURL, http.MethodGet, nil, out) }

func (c *client) post(rawURL string, in any) error { return c.do(rawURL, http.MethodPost, in, nil) }

func (c *client) do(rawURL, method string, in, out any) error {
	_, err := c.open(rawURL, method, in)
	return err
}

func (c *client) open(rawURL, method string, in any) (any, error) {
	uri, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(method, uri.String(), nil)
	if err != nil {
		return nil, err
	}
	return c.client.Do(req)
}
`, []string{"requests GET /api/repos/{} 19:15", "requests POST /api/repos/{}/cron 24:16"},
			[]string{"client go:example.com/m/p.client.do#0 prefix= method=", "client go:example.com/m/p.client.get#0 prefix= method=GET",
				"client go:example.com/m/p.client.open#0 prefix= method=", "client go:example.com/m/p.client.post#0 prefix= method=POST"}},
		// A look-alike: a format a variable holds is not read (its value is not the constant's),
		// and a constant of the format that is no path is no request.
		{"a Sprintf of a variable format", head("fmt", "net/http") + `const pathRepo = "%s/api/repos/%d"

func F(addr string, id int) {
	pathRepo := "%s/other/%d"
	http.Get(fmt.Sprintf(pathRepo, addr, id))
}
`, nil, nil},
		{"a wrapper of a computed prefix", head("net/http") + `func get(v, path string) { http.Get("/api/" + v + path) }

func rel(path string) { http.Get("api/" + path) }

func query(q string) { http.Get("/api/search?q=" + q) }
`, []string{"requests GET /api/search 11:33"}, []string{"client go:example.com/m/p.get#1 prefix=/api/{} method=GET", "client go:example.com/m/p.rel#0 prefix= method=GET unknown"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := extract(t, testOptions, "p/client.go", []byte(tt.src))
			if got := anchorLines(f, graph.AnchorRoute); !slices.Equal(got, tt.want) {
				t.Errorf("requests\ngot  %q\nwant %q", got, tt.want)
			}
			if got := clientLines(f); !slices.Equal(got, tt.wrappers) {
				t.Errorf("wrappers\ngot  %q\nwant %q", got, tt.wrappers)
			}
		})
	}
}

// A TypeScript client that wraps its requests: a method or function of the module whose
// parameter is the path of the request it makes (through fetch, a fetch passed in, or another
// wrapper), under a prefix the class's fields or the module's constants give; a call of it with a
// path is a request of that path, and a call of another module's wrapper (an imported function,
// class or client instance; a namespace's function; a field, parameter or variable of an imported
// class) a request through it, resolved by the mount table.
func TestTSClientWrappers(t *testing.T) {
	tests := []struct {
		name, path, src string
		want, wrappers  []string
	}{
		{"a class wrapping a fetch passed in", "web/src/http.ts", `import type { WebConfig } from "./config.ts";
const API_PREFIX = "/api";
export type Fetch = typeof fetch;
export class HttpClient {
  private readonly base: string;
  private readonly fetchImpl: Fetch;
  constructor(config: WebConfig, fetchImpl: Fetch = fetch) {
    this.base = config.apiUrl + API_PREFIX;
    this.fetchImpl = fetchImpl;
  }
  get<T>(path: string): Promise<T> { return this.request<T>("GET", path); }
  post<T>(path: string, body?: unknown): Promise<T> { return this.request<T>("POST", path, body); }
  health() { return this.get("/health"); }
  private async request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const res = await this.fetchImpl(this.base + path, { method, body: JSON.stringify(body) });
    return (await res.json()) as T;
  }
}
`, []string{"requests GET /api/health 13:30"},
			[]string{"client ts:web/src/http#HttpClient.get#0 prefix=/api method=GET", "client ts:web/src/http#HttpClient.post#0 prefix=/api method=POST",
				"client ts:web/src/http#HttpClient.request#1 prefix=/api method="}},
		{"calls of an imported class's wrapper", "web/src/orders.ts", `import type { HttpClient } from "./http.ts";
export class OrdersApi {
  private readonly http: HttpClient;
  constructor(http: HttpClient) { this.http = http; }
  list() { return this.http.get<OrderDTO[]>("/orders"); }
  get(id: string) { return this.http.get(` + "`/orders/${encodeURIComponent(id)}`" + `); }
  cancel(id: string) { return this.http.post(` + "`/orders/${id}/cancel`" + `); }
}
export class Carts {
  constructor(private readonly api: HttpClient) {}
  one(id: string) { return this.api.get("/carts/" + id); }
}
export function load(c: HttpClient) {
  const k = new HttpClient();
  c.get("/a");
  return k.post("/b");
}
`, []string{"requests * /a 15:9 via ts:web/src/http#HttpClient.get#0", "requests * /b 16:17 via ts:web/src/http#HttpClient.post#0",
			"requests * /carts/{} 11:41 via ts:web/src/http#HttpClient.get#0", "requests * /orders 5:45 via ts:web/src/http#HttpClient.get#0",
			"requests * /orders/{} 6:42 via ts:web/src/http#HttpClient.get#0", "requests * /orders/{}/cancel 7:46 via ts:web/src/http#HttpClient.post#0"},
			// one's id ends its path: a caller's path would be requested through it too.
			[]string{"client ts:web/src/orders#Carts.one#0 prefix=/carts method= under=ts:web/src/http#HttpClient.get#0"}},
		{"a function wrapping fetch", "web/src/api.ts", `const BASE = "/api/v1";
export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const url = BASE + path;
  return (await fetch(url, init)).json();
}
export const get = (p: string) => api(p);
export function orders() { return api("/orders"); }
export function cancel(id: string) { return api(` + "`/orders/${id}/cancel`" + `, { method: "POST" }); }
export function search(q: string) { return fetch(` + "`/api/v1/search?q=${q}`" + `); }
const timed = (url: string, init: RequestInit = {}) => resilientFetch(url, { ...init, signal: AbortSignal.timeout(5) });
export const upload = () => timed("/api/v1/uploads", { method: "PUT" });
export const spread = (init: RequestInit) => fetch("/api/v1/spread", { ...init });
export function user(id: string) { return fetch(` + "`/api/v1/users/${id}`" + `); }
`, []string{"requests * /api/v1/spread 12:52", "requests GET /api/v1/orders 7:39", "requests GET /api/v1/search 9:50",
			"requests GET /api/v1/users/{} 13:49", "requests POST /api/v1/orders/{}/cancel 8:49", "requests PUT /api/v1/uploads 11:35"},
			[]string{"client ts:web/src/api#api#0 prefix=/api/v1 method=", "client ts:web/src/api#get#0 prefix=/api/v1 method=GET",
				"client ts:web/src/api#timed#0 prefix= method=", "client ts:web/src/api#user#0 prefix=/api/v1/users method=GET"}},
		{"a client instance a module exports", "web/src/client.ts", `import axios from "axios";
export const api = axios.create({ baseURL: "/api" });
`, nil, []string{"client ts:web/src/client#api.delete#0 prefix=/api method=DELETE", "client ts:web/src/client#api.get#0 prefix=/api method=GET",
			"client ts:web/src/client#api.head#0 prefix=/api method=HEAD", "client ts:web/src/client#api.options#0 prefix=/api method=OPTIONS",
			"client ts:web/src/client#api.patch#0 prefix=/api method=PATCH", "client ts:web/src/client#api.post#0 prefix=/api method=POST",
			"client ts:web/src/client#api.put#0 prefix=/api method=PUT"}},
		{"calls of imported functions and instances", "web/src/use.ts", `import { api } from "./client";
import * as http from "./http";
import { getJSON } from "./json";
import path from "node:path";
api.get("/orders");
http.get("/x");
getJSON("/carts/1");
console.log("/x/y");
path.join("/a", "b");
getJSON("relative");
`, []string{"requests * /carts/1 7:9 via ts:web/src/json#getJSON#0", "requests * /orders 5:9 via ts:web/src/client#api.get#0",
			"requests * /x 6:10 via ts:web/src/http#get#0"}, nil},
		{"a parameter or local shadowing an imported wrapper", "web/src/shadow.ts", `import { request } from "./http.ts";
import * as api from "./api.ts";
export function viaParam(request: (url: string) => unknown) {
  return request("/api/parameter");
}
export function viaLocal() {
  const request = (channel: string) => channel;
  const api = { get: (s: string) => s };
  api.get("/api/local");
  return request("/api/local");
}
export const viaImport = () => request("/api/imported");
`, []string{"requests * /api/imported 12:40 via ts:web/src/http#request#0"}, nil},
		{"paths a call's arguments name without a slash", "web/src/orders.ts", `import { http } from "./http.ts";
import { orders } from "./api.ts";
const ORDERS = "/orders";
export function all() {
  const u = ORDERS;
  return http.get(u);
}
export class Orders {
  private path = "/orders/open";
  constructor(private readonly client: typeof http) {}
  open() { return http.get(this.path); }
}
orders.list(ORDERS);
`, []string{"requests * /orders 13:13 via ts:web/src/api#orders.list#0", "requests * /orders 6:19 via ts:web/src/http#http.get#0",
			"requests * /orders/open 11:28 via ts:web/src/http#http.get#0"}, nil},
		{"a class's wrapper called before the class", "web/src/api.ts", `export function load(api: Api) {
  return api.get("/x");
}
export class Api {
  get(path: string) { return fetch("/api" + path); }
}
`, []string{"requests GET /api/x 2:18"}, []string{"client ts:web/src/api#Api.get#0 prefix=/api method=GET"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := extract(t, testOptions, tt.path, []byte(tt.src))
			if got := anchorLines(f, graph.AnchorRoute); !slices.Equal(got, tt.want) {
				t.Errorf("requests\ngot  %q\nwant %q", got, tt.want)
			}
			if got := clientLines(f); !slices.Equal(got, tt.wrappers) {
				t.Errorf("wrappers\ngot  %q\nwant %q", got, tt.wrappers)
			}
		})
	}
}

// The routes a Go file registers through a function of its own are declared where the pattern is
// written, by the call that writes it.
func TestGoRouteHelpers(t *testing.T) {
	const head = "package a\n\nimport \"net/http\"\n\ntype S struct{ mux *http.ServeMux }\n\n"
	for _, tt := range []struct {
		name, src string
		want      []string
	}{
		{"a closure", head + `func (s *S) routes() {
	m := s.mux
	api := func(pattern string, h http.HandlerFunc) { m.Handle(pattern, s.authed(h)) }
	api("GET /api/history", s.history)
	api("GET /api/history/{id}", s.record)
	m.HandleFunc("GET /api/identity", s.identity)
	{
		api := func(p string, h http.HandlerFunc) { log(p) }
		api("GET /api/none", s.history)
	}
}
`, []string{"defines GET /api/history 10:7", "defines GET /api/history/{} 11:7", "defines GET /api/identity 12:16"}},
		{"a method and a function, the method joined to the path", head + `func (s *S) get(path string, h http.HandlerFunc) { s.on("GET", path, h) }
func (s *S) on(method, path string, h http.HandlerFunc) { s.mux.HandleFunc(method+" "+path, h) }
func add(m *http.ServeMux, path string, h http.HandlerFunc) { m.HandleFunc("POST /api"+path, h) }
func (s *S) routes() {
	s.get("/api/a", s.a)
	s.on("PUT", "/api/b", s.b)
	add(s.mux, "/c", s.c)
	other("/api/d", s.d)
}
`, []string{"defines GET /api/a 11:9", "defines POST /api/c 13:14", "defines PUT /api/b 12:15"}},
		{"a pattern the caller computes, and a router the helper makes", head + `func (s *S) routes(p string) {
	api := func(pattern string, h http.HandlerFunc) { s.mux.Handle(pattern, h) }
	api("GET "+p, s.a)
	own := func(pattern string, h http.HandlerFunc) { m := http.NewServeMux(); m.Handle(pattern, h) }
	own("GET /lost", s.a)
}
`, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := extract(t, testOptions, "a/a.go", []byte(tt.src))
			var got []string // what a "GET /x" text alone says is a request
			for _, l := range anchorLines(f, graph.AnchorRoute) {
				if strings.HasPrefix(l, "defines ") {
					got = append(got, strings.TrimSuffix(l, " declared from=S#routes()."))
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("routes\ngot  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// A client whose calls go through functions of its own function (web/src/core/api.ts): each is a
// wrapper in its scope, over the one that calls fetch with the caller's options.
func TestTSClientWrappersInsideAFunction(t *testing.T) {
	f := extract(t, testOptions, "web/src/api.ts", []byte(`export function createApi(base: string) {
  const get = async <T>(path: string): Promise<T> => (await send(path)).json() as Promise<T>;
  const post = async <T>(path: string, body: object = {}): Promise<T> => {
    return (await send(path, { method: 'POST', body: JSON.stringify(body) })).json() as Promise<T>;
  };
  async function send(path: string, init: RequestInit = {}): Promise<Response> {
    const r = await fetch(path, { ...init, headers: {} });
    if (r.status === 409) return send(path, init);
    return r;
  }
  function item(id: string) {
    const get = (key: string) => cache[key];
    get('/not/a/request');
    return other(id);
  }
  const under = (path: string) => fetch(`+"`/${base}/x`"+`);
  return {
    history: (query = {}) => get(`+"`/api/history${queryString({ ...query })}`"+`),
    record: (id: string) => get(`+"`/api/history/${encodeURIComponent(id)}`"+`),
    submit: (params: object) => post('/api/jobs', params),
    events: (signal: AbortSignal) => send('/api/events', { signal }),
    drop: (id: string) => send(`+"`/api/jobs/${id}`"+`, { method: 'DELETE' }),
    any: (o: RequestInit) => send('/api/any', o),
  };
}
export const viaOuter = (path: string) => {
  const once = () => fetch('/api' + path);
  return once();
};
viaOuter('/outer');
`))
	want := []string{"requests * /api/any 23:35", "requests DELETE /api/jobs/{} 22:32", "requests GET /api/events 21:43",
		"requests GET /api/history 18:34", "requests GET /api/history/{} 19:33", "requests GET /api/outer 30:10",
		"requests GET /{}/x 16:41", "requests POST /api/jobs 20:38"}
	if got := anchorLines(f, graph.AnchorRoute); !slices.Equal(got, want) {
		t.Errorf("requests\ngot  %q\nwant %q", got, want)
	}
}

// A module of many constants still finds the path a call's argument names by one of them.
func TestTSClientWrapperManyConstants(t *testing.T) {
	var src strings.Builder
	src.WriteString("import { orders } from \"./api.ts\";\n")
	for i := range 80 {
		fmt.Fprintf(&src, "const C%d = \"/c%d\";\n", i, i)
	}
	src.WriteString("orders.list(C79);\n")
	f := extract(t, testOptions, "web/src/many.ts", []byte(src.String()))
	want := []string{"requests * /c79 82:13 via ts:web/src/api#orders.list#0"}
	if got := anchorLines(f, graph.AnchorRoute); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A page global: a server writes window.NAME = … into the script it renders (Woodpecker's
// web-config.js template), the browser code reads window.NAME. The Go string's assignment defines
// it, inferred; a read or an assignment in TypeScript is declared. Look-alikes: a browser's own
// globals, a comparison, a lower-case name, a local named window, and a name in a string that is
// not assigned.
func TestPageGlobalAnchors(t *testing.T) {
	for _, tt := range []struct {
		name, path, src string
		want            []string
	}{
		{"a Go template sets them", "p/config.go", "package p\n\nconst configTemplate = `\nwindow.APP_USER = {{ json .user }};\nwindow.APP_CSRF = \"{{ .csrf }}\";\nwindow.location = \"/\";\nif (window.APP_MODE == 1) {}\n`\n\nvar note = \"set window.APP_NOTE in the template\"\n",
			[]string{"defines APP_CSRF 5:8 inferred from=configTemplate.", "defines APP_USER 4:8 inferred from=configTemplate."}},
		{"the browser code reads them", "web/src/config.ts", "declare global { interface Window { APP_USER: unknown } }\nexport const user = window.APP_USER;\nexport const csrf = globalThis.__APP_CSRF__;\nwindow.APP_READY = true;\nconst href = window.location.href;\nconst url = new window.URL('/');\nconst lower = window.app_user;\nfunction f(window: { APP_USER: string }) { return window.APP_USER; }\n",
			[]string{"defines APP_READY 4:8 declared", "uses APP_USER 2:28 declared from=user.", "uses __APP_CSRF__ 3:32 declared from=csrf."}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := anchorLines(extract(t, testOptions, tt.path, []byte(tt.src)), graph.AnchorGlobal)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// Requests written as text (routetext.go): a string written whole as a method and a URL, and a
// table's row of a method and a path, in Go and TypeScript; what is not one, and a line whose
// route the code itself defines or requests, gives none.
func TestRouteText(t *testing.T) {
	goHead := "package p\n\nimport (\n\t\"net/http\"\n\t\"testing\"\n)\n\n"
	tests := []struct {
		name, path, src string
		want            []string
	}{
		{"go table rows", "p/api_test.go", goHead + "func TestA(t *testing.T) {\n\tcases := []struct{ method, path, body string; code int }{\n" +
			"\t\t{\"POST\", \"/api/orders\", `{}`, 201},\n\t\t{\"GET\", \"/api/orders/7\", \"\", 404},\n\t\t{http.MethodPost, \"/api/orders/1/cancel\", \"\", 200},\n" +
			"\t\t{method: \"get\", path: \"/api/carts\"},\n\t}\n\t_ = cases\n}\n",
			[]string{"requests GET /api/carts 13:25", "requests GET /api/orders/7 11:11", "requests POST /api/orders 10:12", "requests POST /api/orders/1/cancel 12:21"}},
		{"go row with a computed base", "p/b_test.go", goHead + "var rows = [][2]string{{\"DELETE\", srvURL + \"/api/orders/1\"}}\n",
			[]string{"requests DELETE /api/orders/1 8:35"}},
		{"go whole strings", "p/c.go", "package p\n\nvar fake = map[string]int{\n\t\"GET http://shop.test/api/orders\": 200,\n\t\"POST /api/orders?x=1\": 201,\n}\n",
			[]string{"requests GET /api/orders 4:2", "requests POST /api/orders 5:2"}},
		{"go not requests", "p/d.go", goHead + "var a = []string{\"GET\", \"POST\"}\nvar b = struct{ m, p string }{\"GET\", \"orders\"}\nvar c = \"get /x\"\nvar d = \"GET me a /x\"\nvar e = [2]string{\"Get\", \"/x\"}\n", nil},
		{"go mux pattern defines, not requests", "p/e.go", goHead + "func H(mux *http.ServeMux) {\n\tmux.HandleFunc(\"GET /api/orders\", nil)\n}\n",
			[]string{"defines GET /api/orders 9:18 declared from=H()."}},
		{"ts fake fetch keys", "web/test/o.test.ts", "const routes = {\n  \"GET http://shop.test/api/orders\": [200, []],\n  'POST http://shop.test/api/orders/1/cancel': [200, {}],\n  \"GET\": 1,\n};\n",
			[]string{"requests GET /api/orders 2:3", "requests POST /api/orders/1/cancel 3:3"}},
		{"ts rows", "web/test/r.test.ts", "const cases = [\n  [\"GET\", \"/api/orders/7\", 404],\n  { method: \"post\", url: `/api/orders/${id}/cancel` },\n  [\"GET\", \"POST\"],\n  { method: \"GET\", headers: {} },\n];\n",
			[]string{"requests GET /api/orders/7 2:11", "requests POST /api/orders/{}/cancel 3:26"}},
		{"ts client call keeps its own fact", "web/c.ts", "import axios from 'axios';\naxios({ method: 'put', url: '/api/carts/1' });\n",
			[]string{"requests PUT /api/carts/1 2:29"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := anchorLines(extract(t, testOptions, tt.path, []byte(tt.src)), graph.AnchorRoute)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

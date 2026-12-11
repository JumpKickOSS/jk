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
		{"no router imported", head("strings") + "func f(m M) {\n\tm.Get(\"/x\", 1)\n\tm.HandleFunc(\"/y\", h)\n}\n", nil},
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

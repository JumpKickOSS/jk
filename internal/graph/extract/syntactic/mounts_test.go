package syntactic

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/envconfig"
)

// mountedRoutes extracts each file, puts every fragment's mounts in one table and is the route
// anchors each file's fragment then declares: "path: GET /api/orders/{} declared".
func mountedRoutes(t *testing.T, files map[string]string) []string {
	t.Helper()
	m := graph.NewMounts()
	var frags []*graph.Fragment
	for _, p := range slices.Sorted(func(yield func(string) bool) {
		for p := range files {
			if !yield(p) {
				return
			}
		}
	}) {
		var f *graph.Fragment
		switch path.Ext(p) {
		case ".properties", ".yml":
			x := envconfig.Properties
			if path.Ext(p) == ".yml" {
				x = envconfig.YAML
			}
			var err error
			if f, err = x.Extract(p, []byte(files[p])); err != nil {
				t.Fatal(err)
			}
		default:
			f = extract(t, testOptions, p, []byte(files[p]))
		}
		m.Put(p, f.Mounts)
		frags = append(frags, f)
	}
	var out []string
	for _, f := range frags {
		for _, a := range m.Apply(f).Anchors {
			if a.Kind == graph.AnchorRoute {
				out = append(out, fmt.Sprintf("%s: %s %s", f.Files[0].Path, a.Name, a.Grade))
			}
		}
	}
	slices.Sort(out)
	return out
}

// A prefix one TypeScript file puts on the routes another declares: Express and Koa's use, Hono's
// route, Fastify's register with its prefix, Nest's global prefix, modules and RouterModule. A
// computed prefix leaves the route its own path, inferred; a router nothing mounts keeps its
// path.
func TestTSRouteMounts(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"express default import, local router, computed prefix", map[string]string{
			"web/src/app.ts": `import express from "express";
import orders from "./routes/orders.js";
import users from "./users";
import { lonely } from "./lonely";
const BASE = "/b";
const app = express();
const api = express.Router();
api.get("/ping", h);
app.use("/api/orders", auth(), orders);
app.use("/api", api);
app.use(config.base, users);
app.use(cors());
app.use("/l", auth(), lonely);
app.use(BASE, api);
app.get("/health", h);
`,
			"web/src/routes/orders.ts": `import { Router } from "express";
const router = Router();
router.get("/:id", h);
router.route("/").post(h);
export default router;
`,
			"web/src/users/index.ts": `import { Router } from "express";
const r = Router();
r.get("/users", h);
export default r;
`,
			"web/src/lonely.ts": `import { Router } from "express";
export const lonely = Router();
lonely.get("/lonely", h);
export const alone = Router();
alone.get("/alone", h);
`},
			[]string{"web/src/app.ts: GET /api/ping declared", "web/src/app.ts: GET /b/ping declared", "web/src/app.ts: GET /health declared",
				"web/src/lonely.ts: GET /alone declared", "web/src/lonely.ts: GET /l/lonely declared",
				"web/src/routes/orders.ts: GET /api/orders/{} declared", "web/src/routes/orders.ts: POST /api/orders declared",
				"web/src/users/index.ts: GET /users inferred"}},
		{"commonjs require, named exports, a chain", map[string]string{
			"web/app.js": `const express = require("express");
const { api } = require("./api");
const usersMod = require("./users");
const app = express();
app.use("/api", api);
app.use("/u", usersMod.users);
app.use("/v1", require("./legacy"));
`,
			"web/api.js": `const express = require("express");
const { users } = require("./users");
const api = express.Router();
api.use("/users/:org", users);
exports.api = api;
`,
			"web/users.js": `const express = require("express");
const users = express.Router();
users.get("/:id", h);
module.exports.users = users;
`,
			"web/legacy.js": `const express = require("express");
const router = express.Router();
router.delete("/old", h);
module.exports = router;
`},
			[]string{"web/legacy.js: DELETE /v1/old declared", "web/users.js: GET /api/users/{}/{} declared", "web/users.js: GET /u/{} declared"}},
		{"namespace import, export list", map[string]string{
			"web/a.ts": `import express from "express";
import * as routes from "./routes";
const app = express();
app.use("/x", routes.items);
`,
			"web/routes.ts": `import { Router } from "express";
const r = Router();
r.get("/items", h);
export { r as items };
`},
			[]string{"web/routes.ts: GET /x/items declared"}},
		{"hono route, koa routes()", map[string]string{
			"web/index.ts": `import { Hono } from "hono";
import books from "./books";
const app = new Hono().basePath("/v2");
app.route("/books", books);
`,
			"web/books.ts": `import { Hono } from "hono";
const app = new Hono();
app.get("/:id", h);
export default app;
`,
			"web/koa.ts": `import Router from "@koa/router";
import sub from "./sub";
const router = new Router({ prefix: "/k" });
router.use("/api", sub.routes(), sub.allowedMethods());
`,
			"web/sub.ts": `import Router from "@koa/router";
const sub = new Router({ prefix: "/v1" });
sub.get("/x", h);
export default sub;
`},
			[]string{"web/books.ts: GET /v2/books/{} declared", "web/sub.ts: GET /k/api/v1/x declared"}},
		{"fastify register", map[string]string{
			"web/server.ts": `import Fastify from "fastify";
import routes from "./routes";
const app = Fastify();
app.register(routes, { prefix: "/api" });
app.register(async (f) => { f.get("/inline", h); }, { prefix: "/in" });
f.get("/after", h);
app.register(import("./dyn"), { prefix: "/dy" });
app.register(sub, { prefix: "/sub" });
app.register(routes, opts);
app.register(import("./named"), { prefix: "/nm" });
async function sub(s) { s.put("/s", h); }
`,
			"web/routes/index.ts": `import type { FastifyInstance } from "fastify";
import items from "./items";
export default async function routes(fastify: FastifyInstance) {
  fastify.get("/", h);
  fastify.register(items, { prefix: "/items" });
}
`,
			"web/routes/items.ts": `import { FastifyPluginAsync } from "fastify";
const items: FastifyPluginAsync = async (app) => {
  app.post("/:id", h);
};
export default items;
`,
			"web/named.ts": `import { FastifyInstance } from "fastify";
async function named(f: FastifyInstance) { f.get("/n", h); }
export default named;
`,
			"web/dyn.ts": `import { FastifyInstance } from "fastify";
export default async function (f: FastifyInstance) { f.get("/d", h); }
`},
			[]string{"web/dyn.ts: GET /dy/d inferred", "web/named.ts: GET /nm/n inferred", "web/routes/index.ts: GET / inferred", "web/routes/index.ts: GET /api inferred",
				"web/routes/items.ts: POST /api/items/{} inferred", "web/routes/items.ts: POST /{} inferred",
				"web/server.ts: GET /after inferred", "web/server.ts: GET /in/inline inferred", "web/server.ts: PUT /sub/s inferred"}},
		{"nest global prefix, modules, RouterModule", map[string]string{
			"web/src/main.ts": `import { NestFactory } from "@nestjs/core";
async function bootstrap() {
  const app = await NestFactory.create(AppModule);
  app.setGlobalPrefix("api");
}
`,
			"web/src/app.module.ts": `import { Module } from "@nestjs/common";
import { RouterModule } from "@nestjs/core";
import { AdminModule } from "./admin/admin.module";
@Module({ imports: [RouterModule.register([{ path: "admin", module: AdminModule, children: [{ path: "v1", children: [ReportsModule] }] }])], controllers: [] })
export class AppModule {}
@Module({ controllers: [ReportsController] })
export class ReportsModule {}
@Controller("reports")
export class ReportsController { @Get() all() {} }
`,
			"web/src/admin/admin.module.ts": `import { Module } from "@nestjs/common";
import { UsersController } from "./users.controller";
@Module({ controllers: [UsersController] })
export class AdminModule {}
`,
			"web/src/admin/users.controller.ts": `import { Controller, Get } from "@nestjs/common";
@Controller("users")
export class UsersController { @Get(":id") one() {} }
`,
			"web/src/orders.module.ts": `import { Module } from "@nestjs/common";
import { OrdersController } from "./orders.controller";
@Module({ controllers: [OrdersController] })
export class OrdersModule {}
`,
			"web/src/orders.controller.ts": `import { Controller, Post } from "@nestjs/common";
@Controller("orders")
export class OrdersController { @Post() create() {} }
`},
			[]string{"web/src/admin/users.controller.ts: GET /api/admin/users/{} declared",
				"web/src/app.module.ts: GET /api/admin/v1/reports declared",
				"web/src/orders.controller.ts: POST /api/orders declared"}},
		{"nest computed global prefix", map[string]string{
			"web/main.ts": `const app = await NestFactory.create(AppModule);
app.setGlobalPrefix(process.env.PREFIX);
`,
			"web/a.controller.ts": `import { Controller, Get } from "@nestjs/common";
@Controller("a")
export class A { @Get() all() {} }
`},
			[]string{"web/a.controller.ts: GET /a inferred"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			slices.Sort(tt.want)
			if got := mountedRoutes(t, tt.files); !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// A prefix one Go file puts on the routes another declares: chi's Mount and Route of another
// package's function, and a router or group passed to a package's function (gin, echo). A
// computed prefix leaves the route its own path, inferred; a method's router is not read.
func TestGoRouteMounts(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"chi", map[string]string{
			"main.go": `package main
import (
	"net/http"
	"github.com/go-chi/chi/v5"
	"example.com/m/orders"
	"example.com/m/users"
)
func main() {
	r := chi.NewRouter()
	r.Mount("/orders", orders.Routes())
	r.Route("/users", users.Register)
	r.Mount("/admin", admin())
	local := chi.NewRouter()
	local.Get("/l", h)
	r.Mount("/local", local)
	r.Mount("/keep", keeper())
	r.Route("/v2", func(r chi.Router) { r.Mount("/orders", orders.Routes()) })
	r.Mount(prefix, users.Routes())
	r.Get("/health", h)
	http.ListenAndServe(":8080", r)
}
func keeper() http.Handler {
	k := chi.NewRouter()
	k.Get("/k", h)
	other := chi.NewRouter()
	other.Get("/o", h)
	_ = func() http.Handler { return other }
	return k
}
func admin() http.Handler {
	r := chi.NewRouter()
	r.Get("/stats", h)
	return r
}
`,
			"orders/routes.go": `package orders
import "github.com/go-chi/chi/v5"
func Routes() chi.Router {
	r := chi.NewRouter()
	r.Get("/{id}", h)
	return r
}
`,
			"users/users.go": `package users
import (
	"github.com/go-chi/chi/v5"
	"example.com/m/orders"
)
func Register(r chi.Router) {
	r.Post("/", h)
	r.Route("/{id}", func(sr chi.Router) { sr.Get("/posts", h) })
	r.HandleFunc("/hf", h)
	r.Mount("/sub", orders.Routes())
}
func Routes() *chi.Mux {
	m := chi.NewMux()
	m.Delete("/x", h)
	return m
}
`},
			[]string{"main.go: GET /admin/stats declared", "main.go: GET /health declared", "main.go: GET /keep/k declared",
				"main.go: GET /local/l declared", "main.go: GET /o declared",
				"orders/routes.go: GET /orders/{} declared", "orders/routes.go: GET /users/sub/{} declared", "orders/routes.go: GET /v2/orders/{} declared",
				"users/users.go: * /users/hf declared", "users/users.go: DELETE /x inferred", "users/users.go: GET /users/{}/posts declared",
				"users/users.go: POST /users declared"}},
		{"gin and echo groups passed", map[string]string{
			"main.go": `package main
import (
	"github.com/gin-gonic/gin"
	"example.com/m/apiv1"
	"example.com/m/items"
	"example.com/m/handlers"
)
func main() {
	r := gin.Default()
	api := r.Group("/api")
	apiv1.Register(api)
	items.Mount(api.Group("/items"))
	h := handlers.New()
	h.Register(r.Group("/h"))
	handlers.Register(r.Group("/hf"))
}
`,
			"apiv1/v1.go": `package apiv1
import (
	"github.com/gin-gonic/gin"
	"example.com/m/deep"
)
func Register(g *gin.RouterGroup) {
	g.GET("/ping", ping)
	sub := g.Group("/sub")
	deep.Add(sub)
}
`,
			"deep/deep.go": `package deep
import "github.com/gin-gonic/gin"
func Add(rg *gin.RouterGroup) { rg.DELETE("/x", h) }
`,
			"items/items.go": `package items
import "github.com/gin-gonic/gin"
func Mount(g *gin.RouterGroup) { g.GET("/", list) }
`,
			"handlers/h.go": `package handlers
import "github.com/gin-gonic/gin"
type H struct{}
func (x *H) Register(g *gin.RouterGroup) { g.POST("/m", h) }
func Register(g *gin.RouterGroup) { g.GET("/f", h) }
`,
			"echo/e.go": `package main
import (
	"github.com/labstack/echo/v4"
	"example.com/m/eapi"
)
func start() {
	e := echo.New()
	eapi.Routes("unused", e.Group("/e"))
}
`,
			"eapi/eapi.go": `package eapi
import "github.com/labstack/echo/v4"
func Routes(name string, g *echo.Group) { g.PUT("/:id", h) }
`},
			[]string{"deep/deep.go: DELETE /api/sub/x declared", "eapi/eapi.go: PUT /e/{} declared",
				"handlers/h.go: GET /hf/f declared", "handlers/h.go: POST /m declared", "items/items.go: GET /api/items declared", "apiv1/v1.go: GET /api/ping declared"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			slices.Sort(tt.want)
			if got := mountedRoutes(t, tt.files); !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// The context path a Java module's application configuration (or JAX-RS's @ApplicationPath) puts
// before the routes its code declares: Spring's servlet context path and servlet path, WebFlux's
// base path, Micronaut's; a profile's file and a later YAML document do not count; a placeholder
// leaves the routes their own paths, inferred; a module with none keeps its routes as declared.
func TestJavaRouteMounts(t *testing.T) {
	spring := "package shop;\nimport org.springframework.web.bind.annotation.*;\n@RestController\n@RequestMapping(\"/carts\")\nclass Carts { @GetMapping(\"/{id}\") Cart one() { return null; } }\n"
	tests := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"spring properties", map[string]string{
			"shop/src/main/java/shop/Carts.java":                  spring,
			"shop/src/main/resources/application.properties":      "server.port=8081\nserver.servlet.context-path=/first\nserver.servlet.context-path=/shop\nspring.mvc.servlet.path=/v1/\n",
			"shop/src/main/resources/application-prod.properties": "server.servlet.context-path=/prod\n",
			"other/src/main/java/shop/Carts.java":                 spring,
		}, []string{"other/src/main/java/shop/Carts.java: GET /carts/{} declared",
			"shop/src/main/java/shop/Carts.java: GET /shop/v1/carts/{} declared"}},
		{"webflux yaml, a later document", map[string]string{
			"src/main/java/shop/R.java":          "package shop;\nimport static org.springframework.web.reactive.function.server.RouterFunctions.*;\nimport static org.springframework.web.reactive.function.server.RequestPredicates.*;\nclass R { RouterFunction<?> r() { return route(GET(\"/ping\"), h); } }\n",
			"src/main/resources/application.yml": "spring:\n  webflux:\n    base-path: \"/api\" # all of it\n---\nspring:\n  webflux:\n    base-path: /other\n",
		}, []string{"src/main/java/shop/R.java: GET /api/ping declared"}},
		{"placeholder, micronaut", map[string]string{
			"a/src/main/java/shop/Carts.java":             spring,
			"a/src/main/resources/application.properties": "server.servlet.context-path=${CTX:/x}\n",
			"b/src/main/java/b/Books.java":                "package b;\nimport io.micronaut.http.annotation.*;\n@Controller(\"/books\")\nclass Books { @Get(\"/{isbn}\") Book one() { return null; } }\n",
			"b/src/main/resources/application.yml":        "micronaut:\n  server:\n    context-path: /m\n",
		}, []string{"a/src/main/java/shop/Carts.java: GET /carts/{} inferred", "b/src/main/java/b/Books.java: GET /m/books/{} declared"}},
		{"jax-rs application path, under the servlet context path", map[string]string{
			"src/main/java/r/App.java":                  "package r;\nimport jakarta.ws.rs.ApplicationPath;\nimport jakarta.ws.rs.core.Application;\n@ApplicationPath(\"rest\")\npublic class App extends Application {}\n",
			"src/main/java/r/Orders.java":               "package r;\nimport jakarta.ws.rs.*;\n@Path(\"/orders\")\npublic class Orders { @GET @Path(\"{id}\") public String one() { return \"\"; } }\n",
			"src/main/resources/application.properties": "server.servlet.context-path=/ctx\n",
			"src/main/java/r/Mvc.java":                  spring,
		}, []string{"src/main/java/r/Mvc.java: GET /ctx/carts/{} declared", "src/main/java/r/Orders.java: GET /ctx/rest/orders/{} declared"}},
		{"jersey application path, javalin beside, a computed application path", map[string]string{
			"a/src/main/java/r/Orders.java":               "package r;\nimport jakarta.ws.rs.*;\n@Path(\"/orders\")\npublic class Orders { @GET public String all() { return \"\"; } }\n",
			"a/src/main/java/r/J.java":                    "package r;\nimport io.javalin.Javalin;\nclass J { void m() { Javalin app = Javalin.create(); app.get(\"/j\", h); } }\n",
			"a/src/main/resources/application.properties": "spring.jersey.application-path=/api\n",
			"b/src/main/java/r/App.java":                  "package r;\nimport jakarta.ws.rs.ApplicationPath;\n@ApplicationPath(App.BASE)\npublic class App extends jakarta.ws.rs.core.Application { static String BASE = System.getenv(\"B\"); }\n",
			"b/src/main/java/r/Orders.java":               "package r;\nimport jakarta.ws.rs.*;\n@Path(\"/orders\")\npublic class Orders { @GET public String all() { return \"\"; } }\n",
		}, []string{"a/src/main/java/r/J.java: GET /j declared", "a/src/main/java/r/Orders.java: GET /api/orders declared",
			"b/src/main/java/r/Orders.java: GET /orders inferred"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			slices.Sort(tt.want)
			if got := mountedRoutes(t, tt.files); !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// A router passed to the standard library or to the router's own package is no mount, nor is a
// Group of what is no router.
func TestGoMountFacts(t *testing.T) {
	f := extract(t, testOptions, "main.go", []byte("package main\nimport (\n\t\"net/http\"\n\t\"github.com/go-chi/chi/v5\"\n\t\"example.com/m/api\"\n)\nfunc main() {\n\tr := chi.NewRouter()\n\tapi.Register(r)\n\thttp.ListenAndServe(\":80\", r)\n\tchi.Walk(r, nil)\n\tapi.Users(db.Group(\"/x\"))\n}\n"))
	var got []string
	for _, m := range f.Mounts {
		got = append(got, m.Scope)
	}
	if want := []string{"go:example.com/m/api.Register#0"}; !slices.Equal(got, want) {
		t.Errorf("mounts %q, want %q", got, want)
	}
}

// A router variable follows lexical scope as a group's prefix does: a router a nested block makes
// under a parameter's name keys the routes declared on it there, and the parameter's key holds
// again after the block.
func TestGoRouterKeysFollowScope(t *testing.T) {
	src := "package p\n\nimport \"github.com/gin-gonic/gin\"\n\nfunc Routes(e *gin.RouterGroup) {\n\t{\n\t\te := gin.New()\n\t\te.GET(\"/a\", h)\n\t}\n\te.GET(\"/b\", h)\n}\n"
	f := extract(t, testOptions, "p/routes.go", []byte(src))
	got := map[string]string{}
	for _, a := range f.Anchors {
		got[a.Name] = a.Scope
	}
	want := map[string]string{"GET /a": "go:example.com/m/p.Routes~e", "GET /b": "go:example.com/m/p.Routes#0"}
	if !maps.Equal(got, want) {
		t.Errorf("route keys %v, want %v", got, want)
	}
}

// mountedRequests extracts each file, puts every fragment's mounts in one table and is the route
// requests each file's fragment then makes: "path: GET /api/orders/{}".
func mountedRequests(t *testing.T, files map[string]string) []string {
	t.Helper()
	m := graph.NewMounts()
	var frags []*graph.Fragment
	for _, p := range slices.Sorted(maps.Keys(files)) {
		f := extract(t, testOptions, p, []byte(files[p]))
		m.Put(p, f.Mounts)
		frags = append(frags, f)
	}
	var out []string
	for _, f := range frags {
		for _, r := range m.Apply(f).Mentions {
			if r.Kind == graph.MentionAnchor && r.AnchorKind == graph.AnchorRoute {
				out = append(out, fmt.Sprintf("%s: %s %d", f.Files[0].Path, r.Text, r.Span.Start.Line))
			}
		}
	}
	slices.Sort(out)
	return out
}

// Requests through a chain of client wrappers across files, the method and prefix carried
// through each level: Woodpecker's web client (a class extending the default export of another
// module, whose _get hands its path to _request, which fetches it under the server's address) and
// its Go SDK (Sprintf of path constants handed to get, do and open of another file).
func TestClientWrapperChainsAcrossFiles(t *testing.T) {
	const apiClient = `export default class ApiClient {
  server: string;
  constructor(server: string) { this.server = server; }
  private async _request(method: string, path: string, data?: unknown): Promise<unknown> {
    const res = await fetch(` + "`${this.server}${path}`" + `, { method, body: JSON.stringify(data) });
    return res.json();
  }
  async _get(path: string) { return this._request('GET', path); }
  async _post(path: string, data?: unknown) { return this._request('POST', path, data); }
  _subscribe(name: string) { return name; }
}
`
	tests := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"a class extending another module's default export", map[string]string{
			"web/src/lib/api/client.ts": apiClient,
			"web/src/lib/api/index.ts": `import ApiClient from './client';
export default class WoodpeckerClient extends ApiClient {
  async getRepo(repoId: number) { return this._get(` + "`/api/repos/${repoId}`" + `); }
  async createCron(repoId: number, cron: unknown) { return this._post(` + "`/api/repos/${repoId}/cron`" + `, cron); }
  async name() { return this._subscribe('/api/stream/events'); }
  async local() { return this.helper('/api/local'); }
}
`,
		}, []string{"web/src/lib/api/index.ts: GET /api/repos/{} 3", "web/src/lib/api/index.ts: POST /api/repos/{}/cron 4"}},
		// Look-alikes: a class extending nothing, and one extending a class that is no client,
		// calling a method of the same name.
		{"a method of the same name no wrapper defines", map[string]string{
			"web/src/lib/api/client.ts": apiClient,
			"web/src/other.ts": `import Base from './base';
export class Plain { async load() { return this._get('/api/repos/1'); } }
export class Derived extends Base { async load() { return this._get('/api/repos/2'); } }
`,
			"web/src/base.ts": "export default class Base {\n  _get(key: string) { return localStorage.getItem(key); }\n}\n",
		}, nil},
		{"Go: Sprintf of path constants through another file's helpers", map[string]string{
			"sdk/client.go": `package sdk

import (
	"net/http"
	"net/url"
)

type client struct {
	addr   string
	client *http.Client
}

func (c *client) get(rawURL string, out any) error { return c.do(rawURL, http.MethodGet, nil, out) }

func (c *client) delete(rawURL string) error { return c.do(rawURL, http.MethodDelete, nil, nil) }

func (c *client) do(rawURL, method string, in, out any) error {
	uri, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, uri.String(), nil)
	if err != nil {
		return err
	}
	_, err = c.client.Do(req)
	return err
}
`,
			"sdk/repo.go": `package sdk

import "fmt"

const (
	pathRepo     = "%s/api/repos/%d"
	pathRepoCron = "%s/api/repos/%d/cron/%d"
	pathLabel    = "%s:%d"
)

func (c *client) Repo(id int64) error {
	uri := fmt.Sprintf(pathRepo, c.addr, id)
	return c.get(uri, nil)
}

func (c *client) CronDelete(repo, cron int64) error {
	return c.delete(fmt.Sprintf(pathRepoCron, c.addr, repo, cron))
}

func (c *client) Label(id int64) error { return c.get(fmt.Sprintf(pathLabel, c.addr, id), nil) }
`,
		}, []string{"sdk/repo.go: DELETE /api/repos/{}/cron/{} 17", "sdk/repo.go: GET /api/repos/{} 13"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mountedRequests(t, tt.files); !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

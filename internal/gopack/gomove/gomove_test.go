package gomove

import (
	"context"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/gopack/gomod"
	"jumpkick.build/jk/internal/osfile/osfiletest"
	"jumpkick.build/jk/protocol"
)

// TestMain gives the go command one private build cache: tests never write the user's.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "gomove-gocache-")
	if err != nil {
		panic(err)
	}
	os.Setenv("GOCACHE", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

var testEnv = []string{"GOPROXY=off", "GOFLAGS=-mod=mod", "GOWORK=off", "CGO_ENABLED=0"}

func needGo(t *testing.T) string {
	t.Helper()
	g, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary on PATH")
	}
	return g
}

// shop is the module most cases start from: a type with its constructor and methods, used from
// another package and from its package's external tests.
var shop = map[string]string{
	"go.mod": "module example.com/shop\n\ngo 1.22\n",
	"catalog/sku.go": `// Package catalog names what is sold.
package catalog

// SKU is a stock keeping unit.
type SKU string
`,
	"inventory/inventory.go": `// Package inventory is the stock ledger.
package inventory

import (
	"fmt"

	"example.com/shop/catalog"
)

// Inventory holds the stock on hand of each SKU.
type Inventory struct {
	onHand map[catalog.SKU]int
}

// New returns an empty [Inventory].
func New() *Inventory {
	return &Inventory{onHand: map[catalog.SKU]int{}}
}

// Receive adds qty units of sku.
func (i *Inventory) Receive(sku catalog.SKU, qty int) { i.onHand[sku] += qty }

// Reserve fails when fewer than qty are on hand.
func (i *Inventory) Reserve(sku catalog.SKU, qty int) error {
	if i.onHand[sku] < qty {
		return fmt.Errorf("cannot reserve %d of %s", qty, sku)
	}
	i.onHand[sku] -= qty
	return nil
}
`,
	"inventory/inventory_test.go": `package inventory_test

import (
	"testing"

	"example.com/shop/catalog"
	"example.com/shop/inventory"
)

func TestReserve(t *testing.T) {
	inv := inventory.New()
	inv.Receive(catalog.SKU("a"), 2)
	if err := inv.Reserve(catalog.SKU("a"), 1); err != nil {
		t.Fatal(err)
	}
}
`,
	"orders/orders.go": `// Package orders takes orders.
package orders

import (
	"example.com/shop/catalog"
	"example.com/shop/inventory"
)

// Desk books orders against an [inventory.Inventory].
type Desk struct{ stock *inventory.Inventory }

// NewDesk is a desk over inv.
func NewDesk(inv *inventory.Inventory) *Desk { return &Desk{stock: inv} }

// Book reserves one sku.
func (d *Desk) Book(sku catalog.SKU) error { return d.stock.Reserve(sku, 1) }

// Fresh is a desk over a new inventory.
func Fresh() *Desk { return NewDesk(inventory.New()) }
`,
}

func with(base map[string]string, over map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range over {
		if v == "" {
			delete(out, k)
			continue
		}
		out[k] = v
	}
	return out
}

// applyChange writes ch to the tree at root as jkd does: edits by the paths before any move,
// then the moves, the new files and the deletions.
func applyChange(t *testing.T, root string, ch *Change) {
	t.Helper()
	byPath := map[string][]protocol.SpanEdit{}
	for _, e := range ch.Edits {
		byPath[e.Path] = append(byPath[e.Path], e)
	}
	for p, es := range byPath {
		fn := filepath.Join(root, filepath.FromSlash(p))
		b, err := os.ReadFile(fn)
		if err != nil {
			t.Fatal(err)
		}
		lines := splitLines(b)
		starts := []int{0}
		for _, l := range lines {
			starts = append(starts, starts[len(starts)-1]+len(l))
		}
		off := func(line, col int) int { return starts[line-1] + col - 1 }
		slices.SortFunc(es, func(a, b protocol.SpanEdit) int { return off(b.Line, b.Col) - off(a.Line, a.Col) })
		for _, e := range es {
			s, x := off(e.Line, e.Col), off(e.EndLine, e.EndCol)
			if string(b[s:x]) != e.Old {
				t.Fatalf("%s:%d: edit's old text %q, file has %q", p, e.Line, e.Old, b[s:x])
			}
			b = append(b[:s:s], append([]byte(e.New), b[x:]...)...)
		}
		if err := os.WriteFile(fn, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range ch.Moves {
		dst := filepath.Join(root, filepath.FromSlash(m.To))
		os.MkdirAll(filepath.Dir(dst), 0o755)
		if err := os.Rename(filepath.Join(root, filepath.FromSlash(m.From)), dst); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range ch.Creates {
		fn := filepath.Join(root, filepath.FromSlash(c.Path))
		if _, err := os.Stat(fn); err == nil {
			t.Fatalf("%s exists already", c.Path)
		}
		os.MkdirAll(filepath.Dir(fn), 0o755)
		if err := os.WriteFile(fn, []byte(c.Text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range ch.Deletes {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(d))); err != nil {
			t.Fatal(err)
		}
	}
}

func writeTree(t *testing.T, root string, tree map[string]string) {
	t.Helper()
	for p, s := range tree {
		fn := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fn), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fn, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const invSym = "go gomod example.com/shop . `example.com/shop/inventory`/Inventory#"

// The moves: each case a module, one type or file move, and what the tree holds after it (each
// moved tree vetted and its tests compiled and run), or the refusal's words with nothing changed.
func TestMove(t *testing.T) {
	goBin := needGo(t)
	type move struct{ file, from, to, symbol string }
	typeMove := func(to string) move { return move{symbol: invSym, file: "inventory/inventory.go", to: to} }
	for _, c := range []struct {
		name    string
		tree    map[string]string
		mv      move
		want    map[string][]string // path: substrings it holds after the move ("" in the list: the file is gone)
		not     map[string][]string // path: substrings it must not hold
		notes   []string
		refusal []string
		env     []string // beside testEnv
		modules []string // the tree's nested modules, vetted too
		half    string   // a directory that did not compile before, taken out before the rest is vetted
	}{
		{name: "a type with its file, to a new package", tree: shop, mv: typeMove("stock.Inventory"),
			want: map[string][]string{
				"stock/inventory.go":          {"// Package stock is the stock ledger.\npackage stock\n", "func New() *Inventory", "func (i *Inventory) Reserve("},
				"inventory/inventory.go":      {""},
				"orders/orders.go":            {"\"example.com/shop/stock\"", "stock *stock.Inventory", "NewDesk(stock.New())", "[stock.Inventory]"},
				"inventory/inventory_test.go": {"inv := stock.New()", "\"example.com/shop/stock\""},
			},
			not:   map[string][]string{"orders/orders.go": {"shop/inventory\""}, "inventory/inventory_test.go": {"shop/inventory\""}},
			notes: []string{"New package stock in stock.", "With it: its methods Receive, Reserve.", "With it: its constructor New"}},
		{name: "a type out of a file that keeps the rest, its methods from another, used in its old package",
			tree: with(shop, map[string]string{
				"inventory/inventory.go": strings.Replace(strings.Replace(shop["inventory/inventory.go"], "// Reserve fails", "// Max is the most a shelf holds.\nconst Max = 100\n\n// Reserve fails", 1), "if i.onHand[sku] < qty {", "if i.onHand[sku] < qty || qty > Max {", 1),
				"inventory/receive.go": `package inventory

// Restock tops inv up by one of every sku it holds.
func Restock(inv *Inventory) {
	for _, sku := range inv.All() {
		inv.Receive(sku, 1)
	}
}
`,
				"inventory/all.go": `package inventory

import "example.com/shop/catalog"

// All is every sku on hand.
func (i *Inventory) All() []catalog.SKU {
	var out []catalog.SKU
	for s := range i.onHand {
		out = append(out, s)
	}
	return out
}
`,
			}), mv: typeMove("stock.Inventory"),
			refusal: []string{"import cycle: example.com/shop/stock → example.com/shop/inventory → example.com/shop/stock", "uses Max of package inventory"}},
		{name: "a type out of a file that keeps the rest, used in its old package",
			tree: with(shop, map[string]string{
				"inventory/inventory.go": strings.Replace(shop["inventory/inventory.go"], "// Reserve fails", "// Max is the most a shelf holds.\nconst Max = 100\n\n// Reserve fails", 1),
				"inventory/receive.go": `package inventory

// Restock tops inv up to Max of every sku it holds.
func Restock(inv *Inventory) {
	for _, sku := range inv.All() {
		inv.Receive(sku, Max)
	}
}
`,
				"inventory/all.go": `package inventory

import "example.com/shop/catalog"

// All is every sku on hand.
func (i *Inventory) All() []catalog.SKU {
	var out []catalog.SKU
	for s := range i.onHand {
		out = append(out, s)
	}
	return out
}
`,
			}), mv: typeMove("stock.Inventory"),
			want: map[string][]string{
				"stock/inventory.go":     {"package stock\n", "type Inventory struct", "func (i *Inventory) All() []catalog.SKU", "func New() *Inventory"},
				"inventory/inventory.go": {"// Package inventory is the stock ledger.", "const Max = 100"},
				"inventory/all.go":       {""},
				"inventory/receive.go":   {"func Restock(inv *stock.Inventory)", "\"example.com/shop/stock\""},
			},
			not: map[string][]string{"inventory/inventory.go": {"fmt", "catalog"}}},
		{name: "a method using an unexported name that stays", tree: with(shop, map[string]string{
			"inventory/limit.go":     "package inventory\n\nfunc limit() int { return 9 }\n",
			"inventory/inventory.go": strings.Replace(shop["inventory/inventory.go"], "i.onHand[sku] += qty }", "i.onHand[sku] += min(qty, limit()) }", 1),
		}), mv: typeMove("stock.Inventory"), refusal: []string{"unexported names", "uses limit (inventory/limit.go:3)", "Try: export them first"}},
		{name: "an unexported field used where it stays", tree: with(shop, map[string]string{
			"inventory/peek.go": "package inventory\n\n// Peek is the raw count.\nfunc Peek(i *Inventory) int { return len(i.onHand) }\n",
		}), mv: typeMove("stock.Inventory"), refusal: []string{"inventory/peek.go:4 uses onHand"}},
		{name: "a name the new package has", tree: with(shop, map[string]string{
			"stock/stock.go": "package stock\n\n// Inventory is another.\ntype Inventory int\n",
		}), mv: typeMove("stock.Inventory"), refusal: []string{"package stock declares Inventory already (stock/stock.go:4)"}},
		{name: "into an existing package that used it", tree: with(shop, map[string]string{
			"stock/stock.go": "package stock\n\nimport \"example.com/shop/inventory\"\n\n// Start is a new inventory.\nfunc Start() *inventory.Inventory { return inventory.New() }\n",
		}), mv: typeMove("stock.Inventory"),
			want: map[string][]string{"stock/stock.go": {"func Start() *Inventory { return New() }"}, "stock/inventory.go": {"package stock"}},
			not:  map[string][]string{"stock/stock.go": {"shop/inventory", "inventory.New"}}},
		{name: "a local named like the new package", tree: with(shop, map[string]string{
			"orders/count.go": "package orders\n\nimport \"example.com/shop/inventory\"\n\n// Count makes one.\nfunc Count() int {\n\tstock := 1\n\t_ = inventory.New()\n\treturn stock\n}\n",
		}), mv: typeMove("stock.Inventory"),
			want: map[string][]string{"orders/count.go": {"stock2 \"example.com/shop/stock\"", "_ = stock2.New()"}}},
		// A package named by its import path: under the module, its directory; outside it, refused
		// (it once made a directory named for the host in the module).
		{name: "a type to a package named by its import path", tree: shop, mv: typeMove("example.com/shop/stock.Inventory"),
			want: map[string][]string{"stock/inventory.go": {"package stock\n"}, "orders/orders.go": {"\"example.com/shop/stock\""}, "inventory/inventory.go": {""}}},
		{name: "a type to an import path outside the module", tree: shop, mv: typeMove("other.com/stock.Inventory"),
			refusal: []string{"other.com/stock is an import path outside module example.com/shop", "Try: give a package under it (example.com/shop/stock.Inventory)"}},
		{name: "a type renamed by the move", tree: shop, mv: typeMove("stock.Ledger"), refusal: []string{"a move keeps the type's name (Inventory)", "Try: move it as stock.Inventory"}},
		{name: "a package name that is not an identifier", tree: shop, mv: typeMove("stock-room.Inventory"), refusal: []string{"not a Go identifier"}},
		{name: "a file another platform builds names it", tree: with(shop, map[string]string{
			"orders/plan9.go": "//go:build plan9\n\npackage orders\n\nimport \"example.com/shop/inventory\"\n\nvar _ = inventory.New\n",
		}), mv: typeMove("stock.Inventory"), refusal: []string{"orders/plan9.go is not built on this platform", "names New"}},
		{name: "its method in a test file", tree: with(shop, map[string]string{
			"inventory/debug_test.go": "package inventory\n\nfunc (i *Inventory) dump() int { return len(i.onHand) }\n",
		}), mv: typeMove("stock.Inventory"), refusal: []string{"in a test file"}},
		{name: "a test of its package using it unqualified", tree: with(shop, map[string]string{
			"inventory/count_test.go": "package inventory\n\nimport \"testing\"\n\nfunc TestCount(t *testing.T) { _ = New() }\n",
		}), mv: typeMove("stock.Inventory"),
			want: map[string][]string{"inventory/count_test.go": {"_ = stock.New()", "\"example.com/shop/stock\""}}},
		{name: "a file to another package", tree: with(shop, map[string]string{
			"inventory/fmt.go": "package inventory\n\nimport \"strconv\"\n\n// Label is a count's label.\nfunc Label(n int) string { return strconv.Itoa(n) + \" on hand\" }\n",
			"inventory/use.go": "package inventory\n\n// Say labels inv's sku.\nfunc Say(n int) string { return Label(n) }\n",
		}), mv: move{from: "inventory/fmt.go", to: "labels/fmt.go"},
			want: map[string][]string{"labels/fmt.go": {"package labels\n", "strconv"}, "inventory/use.go": {"return labels.Label(n)", "\"example.com/shop/labels\""}, "inventory/fmt.go": {""}}},
		{name: "a file of methods of a type declared elsewhere", tree: with(shop, map[string]string{
			"inventory/more.go": "package inventory\n\n// Count is the skus.\nfunc (i *Inventory) Count() int { return len(i.onHand) }\n",
		}), mv: move{from: "inventory/more.go", to: "stock/more.go"}, refusal: []string{"declares methods of Inventory", "Try: move the type with rename inventory.Inventory stock.Inventory"}},
		{name: "a file with go:embed", tree: with(shop, map[string]string{
			"inventory/data.go": "package inventory\n\nimport _ \"embed\"\n\n//go:embed data.txt\nvar Data string\n", "inventory/data.txt": "x\n",
		}), mv: move{from: "inventory/data.go", to: "stock/data.go"}, refusal: []string{"//go:embed line (line 5)"}},
		{name: "a file with go:generate", tree: with(shop, map[string]string{
			"inventory/gen.go": "package inventory\n\n//go:generate echo hi\n\n// G is generated.\nconst G = 1\n",
		}), mv: move{from: "inventory/gen.go", to: "stock/gen.go"}, refusal: []string{"//go:generate line (line 3)", "Try: move that line to a file that stays"}},
		{name: "a file within its directory", tree: shop, mv: move{from: "inventory/inventory.go", to: "inventory/ledger.go"}},
		{name: "an external test file", tree: with(shop, map[string]string{"stock/stock.go": "package stock\n"}),
			mv:   move{from: "inventory/inventory_test.go", to: "stock/inventory_test.go"},
			want: map[string][]string{"stock/inventory_test.go": {"package stock_test\n", "inv := inventory.New()"}}},
		{name: "a cycle through an existing package", tree: with(shop, map[string]string{
			"inventory/inventory.go": strings.Replace(strings.Replace(shop["inventory/inventory.go"], "// Reserve fails", "// Max is the most a shelf holds.\nconst Max = 100\n\n// Reserve fails", 1), "if i.onHand[sku] < qty {", "if i.onHand[sku] < qty || qty > Max {", 1),
			"inventory/first.go":     "package inventory\n\nimport \"example.com/shop/catalog\"\n\n// First is the first sku.\nconst First catalog.SKU = \"a\"\n",
		}), mv: typeMove("catalog.Inventory"), refusal: []string{"import cycle: example.com/shop/catalog → example.com/shop/inventory → example.com/shop/catalog", "uses Max of package inventory"}},
		{name: "an import path, and the old package imported under another name", tree: with(shop, map[string]string{
			"orders/alias.go": "package orders\n\nimport inv \"example.com/shop/inventory\"\n\n// Spare is a spare inventory.\nvar Spare = inv.New()\n",
		}), mv: typeMove("example.com/shop/internal/stock.Inventory"),
			want: map[string][]string{"internal/stock/inventory.go": {"package stock\n"}, "orders/alias.go": {"var Spare = stock.New()", "\"example.com/shop/internal/stock\""}},
			not:  map[string][]string{"orders/alias.go": {"inv "}}},
		{name: "a directory from the module's root", tree: shop, mv: typeMove("internal/stock.Inventory"),
			want: map[string][]string{"internal/stock/inventory.go": {"package stock\n"}}},
		{name: "a package name two packages have", tree: with(shop, map[string]string{
			"a/stock/s.go": "package stock\n", "b/stock/s.go": "package stock\n",
		}), mv: typeMove("stock.Inventory"), refusal: []string{"stock names 2 packages: example.com/shop/a/stock, example.com/shop/b/stock"}},
		{name: "an unexported type used where it stays", tree: with(shop, map[string]string{
			"inventory/bin.go": "package inventory\n\ntype bin struct{ n int }\n\n// Bins counts.\nfunc Bins() int { return bin{n: 1}.n }\n",
		}), mv: move{symbol: "go gomod example.com/shop . `example.com/shop/inventory`/bin#", file: "inventory/bin.go", to: "stock.bin"},
			refusal: []string{"uses bin (inventory/bin.go:3)"}},
		{name: "a method in a generated file", tree: with(shop, map[string]string{
			"inventory/gen.go": "// Code generated by hand. DO NOT EDIT.\n\npackage inventory\n\n// Size is the count.\nfunc (i *Inventory) Size() int { return len(i.onHand) }\n",
		}), mv: typeMove("stock.Inventory"), refusal: []string{"inventory/gen.go is generated", "then run go generate"}},
		{name: "doc links in its old package", tree: with(shop, map[string]string{
			"inventory/doc.go": "package inventory\n\n// Kind says what [Inventory] and [Inventory.Reserve] are, and [New].\nconst Kind = \"ledger\"\n",
		}), mv: typeMove("stock.Inventory"),
			want: map[string][]string{"inventory/doc.go": {"[example.com/shop/stock.Inventory]", "[example.com/shop/stock.Inventory.Reserve]", "[example.com/shop/stock.New]"}}},
		{name: "a use whose value has its package's name", tree: with(shop, map[string]string{
			"inventory/example_test.go": "package inventory_test\n\nimport \"example.com/shop/inventory\"\n\nfunc Example() {\n\tinventory := inventory.New()\n\tinventory.Receive(\"a\", 1)\n}\n",
		}), mv: move{from: "inventory/inventory.go", to: "stock/inventory.go"},
			want: map[string][]string{"inventory/example_test.go": {"inventory := stock.New()\n\tinventory.Receive("}},
			not:  map[string][]string{"inventory/example_test.go": {"shop/inventory\""}}},
		{name: "a type of a group", tree: with(shop, map[string]string{
			"inventory/group.go": "package inventory\n\ntype (\n\t// Bin holds.\n\tBin struct{ N int }\n\n\t// Rack holds bins.\n\tRack struct{ Bins []Bin }\n\n\tshelf int\n)\n",
		}), mv: move{symbol: "go gomod example.com/shop . `example.com/shop/inventory`/Rack#", file: "inventory/group.go", to: "example.com/shop/racks.Rack"},
			want: map[string][]string{"racks/rack.go": {"// Rack holds bins.\ntype Rack struct{ Bins []inventory.Bin }"}, "inventory/group.go": {"Bin struct{ N int }", "shelf int"}}},
		{name: "a moved file that imports another package of its old one's name", tree: with(shop, map[string]string{
			"other/inventory-go/i.go": "package inventory\n\n// Zero is none.\nconst Zero = 0\n",
			"inventory/count.go":      "package inventory\n\nimport inventory \"example.com/shop/other/inventory-go\"\n\n// Max is the most.\nconst Max = inventory.Zero + 9\n",
			"inventory/plain.go":      "package inventory\n\nimport \"example.com/shop/other/inventory-go\"\n\n// Least is the least, of Max.\nconst Least = inventory.Zero + Max - Max\n",
		}), mv: move{from: "inventory/plain.go", to: "limits/plain.go"},
			want: map[string][]string{"limits/plain.go": {"inventory2 \"example.com/shop/inventory\"", "inventory.Zero + inventory2.Max - inventory2.Max"}}},
		// Modules the go command does not build with the one moved in (nested ones, no go.work): each
		// that imports the package is edited, by the path it imports it by.
		{name: "importers in nested modules", tree: with(shop, map[string]string{
			"ext/go.mod":          "module example.com/shop/ext\n\ngo 1.22\n\nrequire example.com/shop v0.0.0\n\nreplace example.com/shop => ../\n",
			"ext/ext.go":          "package ext\n\nimport \"example.com/shop/inventory\"\n\n// E is one, as [inventory.New] makes it.\nvar E = inventory.New()\n",
			"ext/sub/ext_test.go": "package sub_test\n\nimport (\n\t\"testing\"\n\n\tinv \"example.com/shop/inventory\"\n)\n\nfunc TestE(t *testing.T) { _ = inv.New() }\n",
			"apart/go.mod":        "module example.com/apart\n\ngo 1.22\n",
			"apart/a.go":          "package apart\n",
		}), mv: typeMove("stock.Inventory"), modules: []string{"ext", "apart"},
			want: map[string][]string{
				"ext/ext.go":          {"\"example.com/shop/stock\"", "[stock.New]", "stock.New()"},
				"ext/sub/ext_test.go": {"\"example.com/shop/stock\"", "stock.New()"},
			}, not: map[string][]string{"ext/ext.go": {"inventory"}}},
		{name: "importers by the path their module replaces", tree: with(shop, map[string]string{
			"other/go.mod": "module example.com/other\n\ngo 1.22\n\nrequire example.com/old/v2 v2.0.0\n\nreplace example.com/old/v2 v2.0.0 => ../\n",
			"other/o.go":   "package main\n\nimport \"example.com/old/v2/catalog\"\n\n// main has a [catalog.SKU].\nfunc main() { _ = catalog.SKU(\"a\") }\n",
			"third/go.mod": "module example.com/third\n\ngo 1.22\n\nrequire example.com/shop v0.0.0\n\nreplace example.com/shop => ../\n",
			"third/t.go":   "package main\n\nimport \"example.com/shop/catalog\"\n\nfunc main() { _ = catalog.SKU(\"a\") }\n",
		}), mv: move{symbol: "go gomod example.com/shop . `example.com/shop/catalog`/SKU#", file: "catalog/sku.go", to: "goods.SKU"}, modules: []string{"other", "third"},
			want: map[string][]string{"other/o.go": {"\"example.com/old/v2/goods\"", "[goods.SKU]", "goods.SKU(\"a\")"}, "third/t.go": {"\"example.com/shop/goods\"", "goods.SKU"}},
			not:  map[string][]string{"other/o.go": {"catalog", "example.com/shop"}}},
		{name: "a file whose importers are in a nested module", tree: with(shop, map[string]string{
			"inventory/fmt.go": "package inventory\n\n// Label is a label.\nfunc Label() string { return \"inv\" }\n",
			"ext/go.mod":       "module example.com/ext\n\ngo 1.22\n\nrequire example.com/shop v0.0.0\n\nreplace example.com/shop => ../\n",
			"ext/ext.go":       "package ext\n\nimport \"example.com/shop/inventory\"\n\n// E is both.\nvar E, F = inventory.New(), inventory.Label()\n",
		}), mv: move{from: "inventory/fmt.go", to: "labels/fmt.go"}, modules: []string{"ext"},
			want: map[string][]string{"ext/ext.go": {"\"example.com/shop/inventory\"", "\"example.com/shop/labels\"", "inventory.New(), labels.Label()"}}},
		{name: "a type of a nested module, used by one beside it", tree: with(shop, map[string]string{
			"lib/go.mod":  "module example.com/lib\n\ngo 1.22\n",
			"lib/a/a.go":  "package a\n\n// T is one.\ntype T int\n",
			"use/go.mod":  "module example.com/use\n\ngo 1.22\n\nrequire example.com/lib v0.0.0\n\nreplace example.com/lib => ../lib\n",
			"use/main.go": "package main\n\nimport \"example.com/lib/a\"\n\nfunc main() { var t a.T; _ = t }\n",
		}), mv: move{symbol: "go gomod example.com/lib . `example.com/lib/a`/T#", file: "lib/a/a.go", to: "b.T"}, modules: []string{"lib", "use"},
			want: map[string][]string{"lib/b/a.go": {"package b"}, "use/main.go": {"var t b.T"}}},
		{name: "a package internal to where it goes", tree: with(shop, map[string]string{
			"other/go.mod": "module example.com/other\n\ngo 1.22\n\nrequire example.com/shop v0.0.0\n\nreplace example.com/shop => ../\n",
			"other/o.go":   "package main\n\nimport \"example.com/shop/inventory\"\n\nfunc main() { _ = inventory.New() }\n",
		}), mv: typeMove("internal/stock.Inventory"), refusal: []string{"other/o.go:5 uses New", "example.com/shop/internal/stock would be internal to example.com/shop"}},
		{name: "a nested module's file another platform builds", tree: with(shop, map[string]string{
			"ext/go.mod":   "module example.com/ext\n\ngo 1.22\n\nrequire example.com/shop v0.0.0\n\nreplace example.com/shop => ../\n",
			"ext/plan9.go": "//go:build plan9\n\npackage ext\n\nimport \"example.com/shop/inventory\"\n\nvar _ = inventory.New\n",
		}), mv: typeMove("stock.Inventory"), refusal: []string{"ext/plan9.go is not built on this platform", "names New"}},
		{name: "a nested module that does not compile", tree: with(shop, map[string]string{
			"ext/go.mod": "module example.com/ext\n\ngo 1.22\n\nrequire example.com/shop v0.0.0\n\nreplace example.com/shop => ../\n",
			"ext/ext.go": "package ext\n\nimport \"example.com/shop/inventory\"\n\nvar E int = inventory.New()\n",
		}), mv: typeMove("stock.Inventory"), refusal: []string{"example.com/ext does not compile here"}},
		{name: "a package that does not compile and does not use it", tree: with(shop, map[string]string{
			"half/half.go": "package half\n\nfunc Half() int { return missing }\n",
		}), mv: typeMove("stock.Inventory"), half: "half", notes: []string{"Not read, as it does not compile: half, which imports neither package."}},
		{name: "a package that does not compile and imports the old one", tree: with(shop, map[string]string{
			"half/half.go": "package half\n\nimport \"example.com/shop/inventory\"\n\nfunc Half() int { return missing + len(inventory.New().String()) }\n",
		}), mv: typeMove("stock.Inventory"), refusal: []string{"example.com/shop/half does not compile here"}},
		{name: "a package that does not compile and imports the new one", tree: with(shop, map[string]string{
			"stock/s.go":   "package stock\n\nconst S = 1\n",
			"half/half.go": "package half\n\nimport \"example.com/shop/stock\"\n\nfunc Half() int { return missing + stock.S }\n",
		}), mv: typeMove("stock.Inventory"), refusal: []string{"example.com/shop/half does not compile here"}},
		{name: "to a package that does not compile", tree: with(shop, map[string]string{
			"stock/s.go": "package stock\n\nconst S = missing\n",
		}), mv: typeMove("stock.Inventory"), refusal: []string{"example.com/shop/stock does not compile here"}},
		{name: "from a package whose tests do not compile", tree: with(shop, map[string]string{
			"inventory/half_test.go": "package inventory\n\nvar _ = missing\n",
		}), mv: typeMove("stock.Inventory"), refusal: []string{"example.com/shop/inventory does not compile here"}},
		{name: "a file from a package that does not compile", tree: with(shop, map[string]string{
			"half/half.go": "package half\n\nconst S = missing\n",
		}), mv: move{from: "half/half.go", to: "whole/half.go"}, refusal: []string{"example.com/shop/half does not compile here"}},
		// A go.work: the modules it uses are built as one, one by a path the other's replace gives it;
		// one it does not use is not.
		{name: "a go.work with a replace to another path, and a module outside it", tree: map[string]string{
			"go.work":     "go 1.22\n\nuse (\n\t./lib\n\t./use\n)\n",
			"lib/go.mod":  "module example.com/lib/v2\n\ngo 1.22\n",
			"lib/a/a.go":  "package a\n\n// T is one.\ntype T int\n",
			"use/go.mod":  "module example.com/use\n\ngo 1.22\n\nrequire example.com/lib v0.0.0\n\nreplace example.com/lib => ../lib\n",
			"use/main.go": "package main\n\nimport \"example.com/lib/a\"\n\nfunc main() { var t a.T; _ = t }\n",
			"ex/go.mod":   "module example.com/ex\n\ngo 1.22\n\nrequire example.com/lib/v2 v2.0.0\n\nreplace example.com/lib/v2 => ../lib\n",
			"ex/main.go":  "package main\n\nimport \"example.com/lib/v2/a\"\n\nfunc main() { var t a.T; _ = t }\n",
		}, env: []string{"GOWORK=", "GOFLAGS="}, mv: move{symbol: "go gomod example.com/lib/v2 . `example.com/lib/v2/a`/T#", file: "lib/a/a.go", to: "b.T"}, modules: []string{"lib", "use", "ex"},
			want: map[string][]string{"use/main.go": {"\"example.com/lib/b\"", "b.T"}, "ex/main.go": {"\"example.com/lib/v2/b\"", "b.T"}}},
		{name: "a type used below testdata by a package a test imports, and by one nothing does", tree: with(shop, map[string]string{
			"inventory/testdata/plug/plug.go": "package plug\n\nimport \"example.com/shop/inventory\"\n\nvar Stock = inventory.New()\n",
			"inventory/testdata/bad/bad.go":   "package bad\n\nimport \"example.com/shop/inventory\"\n\nvar Stock int = inventory.New()\n",
			"inventory/plug_test.go":          "package inventory_test\n\nimport \"example.com/shop/inventory/testdata/plug\"\n\nvar _ = plug.Stock\n",
		}), mv: typeMove("stock.Inventory"),
			want: map[string][]string{"inventory/testdata/plug/plug.go": {"\"example.com/shop/stock\"", "stock.New()"}, "inventory/testdata/bad/bad.go": {"inventory.New()"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, c.tree)
			env := append(slices.Clone(testEnv), c.env...)
			ld := Loader{GoBin: goBin, Env: env, Root: root, Dir: root}
			var ch *Change
			var err error
			if c.mv.symbol != "" {
				ch, err = MoveType(context.Background(), ld, c.mv.symbol, c.mv.file, c.mv.to)
			} else {
				ch, err = MoveFile(context.Background(), ld, c.mv.from, c.mv.to)
			}
			if len(c.refusal) > 0 {
				msg, ok := IsRefusal(err)
				if !ok {
					t.Fatalf("want a refusal, got %v, %+v", err, ch)
				}
				for _, w := range c.refusal {
					if !strings.Contains(msg, w) {
						t.Errorf("refusal %q lacks %q", msg, w)
					}
				}
				if !strings.Contains(msg, "\nTry: ") {
					t.Errorf("refusal without a Try line: %q", msg)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range c.notes {
				if !slices.ContainsFunc(ch.Notes, func(s string) bool { return strings.Contains(s, n) }) {
					t.Errorf("notes %q lack %q", ch.Notes, n)
				}
			}
			applyChange(t, root, ch)
			read := func(p string) (string, bool) {
				b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
				return string(b), err == nil
			}
			for p, ws := range c.want {
				s, ok := read(p)
				for _, w := range ws {
					if w == "" {
						if ok {
							t.Errorf("%s is still there:\n%s", p, s)
						}
						continue
					}
					if !strings.Contains(s, w) {
						t.Errorf("%s lacks %q:\n%s", p, w, s)
					}
				}
			}
			for p, ns := range c.not {
				s, _ := read(p)
				for _, n := range ns {
					if strings.Contains(s, n) {
						t.Errorf("%s still holds %q:\n%s", p, n, s)
					}
				}
			}
			if c.half != "" {
				if err := os.RemoveAll(filepath.Join(root, c.half)); err != nil {
					t.Fatal(err)
				}
			}
			for _, mod := range append([]string{"."}, c.modules...) {
				if _, ok := read(mod + "/go.mod"); !ok {
					continue
				}
				apart, err := gomod.Apart(slices.Concat(os.Environ(), env), filepath.Join(root, mod))
				if err != nil {
					t.Fatal(err)
				}
				for _, args := range [][]string{{"vet", "./..."}, {"test", "-count=1", "./..."}} {
					cmd := exec.Command(goBin, args...)
					cmd.Dir = filepath.Join(root, mod)
					cmd.Env = slices.Concat(os.Environ(), env, apart)
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Errorf("go %s in %s after the move: %v\n%s\nchange: %+v", args[0], mod, err, out, ch)
					}
				}
			}
		})
	}
}

// TestMoveThroughALink moves in a module reached through a link (macOS's temporary
// directories are such a link, /var to /private/var; a junction on Windows): the go command resolves the link when its
// working directory is not spelled as PWD says, and the answer must still be in the caller's
// paths, relative to the root it was given.
func TestMoveThroughALink(t *testing.T) {
	goBin := needGo(t)
	for _, c := range []struct {
		name string
		// rootLink, dirLink: whether Root and Dir are spelled through the link.
		rootLink, dirLink bool
		file              bool
	}{
		{name: "a type, root and member through the link", rootLink: true, dirLink: true},
		{name: "a file, root and member through the link", rootLink: true, dirLink: true, file: true},
		{name: "a type, the root through the link, the member resolved", rootLink: true},
		{name: "a type, the root resolved, the member through the link", dirLink: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			real := t.TempDir()
			link := filepath.Join(t.TempDir(), "link")
			osfiletest.DirLink(t, real, link)
			writeTree(t, real, with(shop, map[string]string{"inventory/fmt.go": "package inventory\n\n// Label is a label.\nfunc Label() string { return \"inv\" }\n"}))
			spell := func(viaLink bool) string {
				if viaLink {
					return link
				}
				return real
			}
			ld := Loader{GoBin: goBin, Env: testEnv, Root: spell(c.rootLink), Dir: spell(c.dirLink)}
			var ch *Change
			var err error
			if c.file {
				ch, err = MoveFile(context.Background(), ld, "inventory/fmt.go", "labels/fmt.go")
			} else {
				ch, err = MoveType(context.Background(), ld, invSym, "inventory/inventory.go", "stock.Inventory")
			}
			if err != nil {
				t.Fatal(err)
			}
			var paths []string
			for _, e := range ch.Edits {
				paths = append(paths, e.Path)
			}
			for _, m := range ch.Moves {
				paths = append(paths, m.From, m.To)
			}
			for _, n := range ch.Creates {
				paths = append(paths, n.Path)
			}
			paths = append(paths, ch.Deletes...)
			if len(paths) == 0 {
				t.Fatalf("an empty change: %+v", ch)
			}
			for _, p := range paths {
				if filepath.IsAbs(p) || strings.HasPrefix(p, "../") || strings.Contains(p, "private") {
					t.Errorf("path %q is not relative to the root %s", p, ld.Root)
				}
			}
			applyChange(t, ld.Root, ch)
			want := "stock/inventory.go"
			if c.file {
				want = "labels/fmt.go"
			}
			if _, err := os.Stat(filepath.Join(real, filepath.FromSlash(want))); err != nil {
				t.Errorf("%s not there after the move: %v (change %+v)", want, err, ch)
			}
			for _, args := range [][]string{{"vet", "./..."}, {"build", "./..."}} {
				cmd := exec.Command(goBin, args...)
				cmd.Dir = real
				cmd.Env = append(os.Environ(), testEnv...)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("go %s after the move: %v\n%s\nchange: %+v", args[0], err, out, ch)
				}
			}
		})
	}
}

// A move reads the packages with its GoBin, on this process's PATH or not: go/packages starts "go" by name.
func TestMoveWithNoGoOnPath(t *testing.T) {
	goBin, err := filepath.EvalSymlinks(needGo(t))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for name, text := range shop {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", t.TempDir())
	ld := Loader{GoBin: goBin, Env: testEnv, Root: root, Dir: root}
	pkgs, err := ld.packages(t.Context(), token.NewFileSet(), []string{"./catalog"})
	if err != nil || len(pkgs) == 0 || len(pkgs[0].Errors) != 0 {
		t.Fatalf("%v, %v", pkgs, err)
	}
}

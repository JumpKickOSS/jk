"""The size ladder's projects: one warehouse application, emitted in Go, Java and TypeScript at
five sizes (1, 5, 20, 100 and 500 main source files), deterministic (seeded, no network).

The model (Model) is built from the rung alone, so the three languages are the same program:
the same packages, types, fields, methods, calls and tests, in each language's idiom. Every task
of the ladder is about one method, `Inventory.reserve` (Go `Reserve`), whose fan-out grows with
the rung, and around it the look-alikes a text tool trips on:

- other types' methods named `reserve` (DockSchedule, BudgetPlan, TruckPool, ShiftRoster,
  RackMap, CreditLine), called in some of the same files and methods as the target;
- `Inventory.reserved`, a prefix of the name, and a field `reserve` and locals named `reserve`;
- a second type named `Inventory` (package `audit`), held beside the target in some files;
- `reserve` inside strings the tests read back (an error message, a describe() text, a history
  entry) and inside a configuration key (`inventory.reserve.max`, in a resource file);
- comments and a README that mention it.

A variant emits the same model after one of the five operations, as a reference solution:
`baseline`, `rename` (reserve -> allocate), `move` (Inventory to package `stock`), `signature`
(a `reason` threaded through the direct callers) and `editask` (reserve refuses a quantity of
zero or less). `hidden(...)` gives each operation's hidden test, and `truth(...)` what the
questions' answers are.

    gen.py OUT [--lang go|java|ts] [--rung N] [--variant V]   # write projects, print the metrics
"""
from __future__ import annotations

import argparse
import functools
import json
import math
import random
import re
from dataclasses import dataclass, field
from pathlib import Path

SEED = 20261215
RUNGS = (1, 5, 20, 100, 500)
LANGS = ("go", "java", "ts")
VARIANTS = ("baseline", "rename", "move", "signature", "editask")

# Per rung: direct-caller units, calls to the target in main sources, second-level callers,
# look-alike types, look-alike calls, area test files, and the traps' counts.
SPEC = {
    1: dict(direct=1, calls=2, second=0, lookalikes=1, la_calls=1, area_tests=0, shadows=1, strings=1, avail=0, audit=0),
    5: dict(direct=1, calls=4, second=1, lookalikes=1, la_calls=2, area_tests=1, shadows=1, strings=1, avail=1, audit=0),
    20: dict(direct=5, calls=10, second=3, lookalikes=2, la_calls=6, area_tests=2, shadows=2, strings=3, avail=3, audit=2),
    100: dict(direct=17, calls=26, second=8, lookalikes=4, la_calls=16, area_tests=4, shadows=5, strings=8, avail=12, audit=8),
    500: dict(direct=58, calls=92, second=20, lookalikes=6, la_calls=50, area_tests=10, shadows=12, strings=24, avail=60, audit=30),
}

# (package, type-name prefix, what the area does)
AREAS = [
    ("orders", "Order", "customer orders from cart to confirmation"),
    ("picking", "Pick", "picking goods off the shelves for an order"),
    ("shipping", "Shipment", "shipments handed to carriers"),
    ("returns", "Return", "goods coming back from customers"),
    ("billing", "Billing", "invoices for shipped orders"),
    ("pricing", "Price", "list prices and price breaks"),
    ("suppliers", "Supplier", "the companies that supply stock"),
    ("purchasing", "Purchase", "purchase orders to suppliers"),
    ("receiving", "Receipt", "goods arriving at the warehouse"),
    ("packing", "Pack", "packing picked goods into parcels"),
    ("carriers", "Carrier", "the carriers that collect parcels"),
    ("customers", "Customer", "customer accounts"),
    ("loyalty", "Loyalty", "loyalty points and tiers"),
    ("promotions", "Promo", "promotions and their rules"),
    ("invoices", "Invoice", "invoice documents"),
    ("payments", "Payment", "payments taken for orders"),
    ("refunds", "Refund", "refunds of payments"),
    ("tax", "Tax", "sales tax by region"),
    ("transfers", "Transfer", "stock moved between warehouses"),
    ("kitting", "Kit", "kits assembled from several SKUs"),
    ("bundles", "Bundle", "bundles sold as one item"),
    ("backorders", "Backorder", "orders waiting for stock"),
    ("forecasting", "Forecast", "demand forecasts"),
    ("replenishment", "Replenish", "topping up pick faces from bulk storage"),
    ("quality", "Quality", "quality checks on received goods"),
    ("recalls", "Recall", "product recalls"),
    ("labels", "Label", "shipping and shelf labels"),
    ("manifests", "Manifest", "carrier manifests"),
    ("routes", "Route", "delivery routes"),
    ("drivers", "Driver", "delivery drivers"),
    ("appointments", "Appointment", "supplier delivery appointments"),
    ("claims", "Claim", "damage and loss claims"),
    ("credits", "StoreCredit", "store credit notes"),
    ("subscriptions", "Subscription", "repeat orders on a schedule"),
    ("wholesale", "Wholesale", "trade customers' orders"),
    ("marketplace", "Marketplace", "orders from marketplaces"),
    ("reviews", "Review", "product reviews"),
    ("notifications", "Notice", "messages to customers"),
    ("alerts", "Alert", "alerts to warehouse staff"),
    ("reports", "Report", "operational reports"),
    ("exports", "Export", "data exports"),
    ("imports", "Import", "data imports"),
    ("compliance", "Compliance", "regulatory checks"),
    ("hazmat", "Hazmat", "hazardous goods handling"),
    ("customs", "Customs", "customs declarations"),
    ("insurance", "Insurance", "shipment insurance"),
    ("gifts", "Gift", "gift wrapping and messages"),
    ("quotes", "Quote", "quotes for trade customers"),
    ("contracts", "Contract", "supply contracts"),
    ("rentals", "Rental", "equipment rentals"),
    ("repairs", "Repair", "repairs of returned goods"),
    ("warranties", "Warranty", "warranty claims"),
    ("staffing", "Staff", "warehouse staffing"),
    ("slotting", "Slot", "where each SKU lives on the shelves"),
    ("cyclecount", "CycleCount", "rolling stock counts"),
    ("yard", "Yard", "trailers in the yard"),
    ("crossdock", "CrossDock", "goods passed straight from inbound to outbound"),
    ("consignment", "Consignment", "stock owned by suppliers"),
    ("samples", "Sample", "free samples"),
    ("preorders", "Preorder", "orders for goods not yet released"),
    ("dropship", "Dropship", "orders shipped by suppliers"),
    ("seasonal", "Seasonal", "seasonal ranges"),
    ("clearance", "Clearance", "clearance of old stock"),
    ("donations", "Donation", "stock given to charities"),
]
ROLES = [
    ("Service", "coordinates"), ("Desk", "handles requests for"), ("Planner", "plans"),
    ("Policy", "decides the rules for"), ("Scheduler", "schedules"), ("Validator", "checks"),
    ("Tracker", "tracks"), ("Coordinator", "coordinates the work of"), ("Router", "routes"),
    ("Monitor", "watches"), ("Builder", "assembles"),
]
VERBS = ["place", "quote", "settle", "amend", "accept", "confirm", "plan", "forecast", "balance", "apply",
         "score", "prepare", "stage", "dispatch", "route", "pack", "label", "weigh", "audit",
         "approve", "submit", "close", "open", "merge", "split", "price", "tally", "verify", "slot",
         "promote", "assign", "batch", "stamp", "file", "rank", "sort", "tag", "flag", "renew"]
COUNTERS = ["handled", "opened", "processed", "seen", "attempts", "runs", "batches", "lines"]
HISTORIES = ["journal", "trail", "notes", "events", "log", "codes", "recent"]
INV_FIELDS = ["inv", "store", "goods", "warehouse", "onHand"]
# The look-alikes: (package, type, field a holder names it by, what it books)
LOOKALIKES = [
    ("docks", "DockSchedule", "schedule", "loading docks by the hour"),
    ("budgets", "BudgetPlan", "spend", "money set aside in a budget"),
    ("fleet", "TruckPool", "trucks", "trucks for a delivery run"),
    ("labor", "ShiftRoster", "roster", "staff for a shift"),
    ("racks", "RackMap", "slots", "rack slots for pallets"),
    ("credits", "CreditLine", "line", "credit against a customer's limit"),
]
AUDIT_FIELDS = ["counts", "shelfAudit", "census"]
PREFIXES = ["A", "B", "K", "X", "SKU-1", "SKU-9", "Z"]
DESCRIBE = [
    "{n}: {does} {what}",
    "{n} {does} {what}",
    "{n}: {does} {what}; reserve stock before confirming",
    "{n}: reserve first, then {verb}",
]
SKU = "SKU-100"


def cap(s: str) -> str:
    return s[:1].upper() + s[1:]


def lower1(s: str) -> str:
    return s[:1].lower() + s[1:]


def snake(s: str) -> str:
    return re.sub(r"(?<!^)(?=[A-Z])", "_", s).lower()


# ------------------------------------------------------------------------------------- the model

@dataclass
class Dep:
    field: str
    kind: str  # inventory | audit | lookalike | unit
    cls: "Cls | None" = None


@dataclass
class Meth:
    name: str
    kind: str  # biz | describe | idle | count
    stmts: list = field(default_factory=list)
    seed: int = 0
    direct: bool = False  # calls Inventory.reserve
    second: bool = False  # calls a direct caller
    text: str = ""  # describe()'s text


@dataclass
class Cls:
    name: str
    pkg: str
    kind: str  # unit | sku | inventory | lookalike | audit | config
    doc: str = ""
    deps: list = field(default_factory=list)
    counter: str = ""
    history: str = ""
    methods: list = field(default_factory=list)
    reserve_field: bool = False
    la_field: str = ""  # a look-alike's holder field name

    def meth(self, name: str) -> Meth:
        return next(m for m in self.methods if m.name == name)


@dataclass
class TestCase:
    name: str
    steps: list


@dataclass
class TestFile:
    pkg: str
    name: str  # the file's stem: OrdersTest, orders_test
    cases: list
    tests_target: bool = False  # tests Inventory itself (moves with it)


class Model:
    def __init__(self, rung: int):
        self.rung = rung
        self.single = rung == 1
        sp = SPEC[rung]
        rng = random.Random(SEED * 1000 + rung)
        self.classes: list[Cls] = []
        root = "shop"
        pk = (lambda p: root) if self.single else (lambda p: p)
        self.sku = Cls("Sku", pk("catalog"), "sku", "a stock-keeping unit, by its code")
        self.inventory = Cls("Inventory", pk("inventory"), "inventory",
                             "the stock on hand of each SKU and how much of it orders have reserved")
        self.classes += [self.sku, self.inventory]
        self.lookalikes = []
        for pkg, name, fld, what in LOOKALIKES[:sp["lookalikes"]]:
            c = Cls(name, pk(pkg), "lookalike", f"books {what}; a booking is reserved once")
            c.la_field = fld
            self.lookalikes.append(c)
        self.classes += self.lookalikes
        self.audit = Cls("Inventory", "audit", "audit",
                         "what a shelf audit counted, by SKU code; not the stock ledger (package inventory)") if sp["audit"] else None
        self.config = Cls("Config", "config", "config", "the shop's settings") if rung >= 20 else None
        for c in (self.audit, self.config):
            if c:
                self.classes.append(c)
        # The units: the application around the inventory.
        units: list[Cls] = []
        if rung >= 20:
            units.append(Cls("Restocker", "inventory", "unit", "tops up the stock on hand from purchase orders"))
        n_units = (1 if self.single else rung - len(self.classes)) - len(units)
        n_areas = max(1, math.ceil(n_units / 8))
        areas = AREAS[:n_areas]
        for i in range(n_units):
            pkg, prefix, what = areas[i % n_areas]
            role, does = ROLES[i // n_areas]
            units.append(Cls(prefix + role, pk(pkg), "unit", f"{does} {what}"))
        self.units = units
        self.classes += units
        # Fields and plain methods of every unit.
        for u in units:
            u.counter = rng.choice(COUNTERS)
            u.history = rng.choice(HISTORIES)
        # Direct callers: units whose methods call Inventory.reserve.
        pool = [u for u in units if u.name != "Restocker"]
        rng.shuffle(pool)
        direct = ([u for u in units if u.name == "Restocker"] + pool)[:sp["direct"]]
        rest = [u for u in units if u not in direct]
        used_verbs: dict[str, set] = {u.name: set() for u in units}

        def verb(u: Cls) -> str:
            v = rng.choice([v for v in VERBS if v not in used_verbs[u.name]])
            used_verbs[u.name].add(v)
            return v

        def add_dep(u: Cls, kind: str, cls: Cls | None = None) -> Dep:
            for d in u.deps:
                if d.kind == kind and d.cls is cls:
                    return d
            if kind == "inventory":
                name = rng.choice(INV_FIELDS)
            elif kind == "audit":
                name = rng.choice(AUDIT_FIELDS)
            elif kind == "lookalike":
                name = cls.la_field
            else:
                name = lower1(cls.name)
            d = Dep(name, kind, cls)
            u.deps.append(d)
            return d

        for u in direct:
            add_dep(u, "inventory")
            u.methods.append(Meth(verb(u), "biz", direct=True, seed=rng.randint(1, 9)))
        calls = len(direct)
        target_calls = {id(m): 1 for u in direct for m in u.methods}
        while calls < sp["calls"]:
            u = rng.choice(direct)
            dm = [m for m in u.methods if m.direct]
            if len(dm) < 3 and rng.random() < 0.5:
                m = Meth(verb(u), "biz", direct=True, seed=rng.randint(1, 9))
                u.methods.append(m)
                target_calls[id(m)] = 1
            else:
                m = rng.choice(dm)
                if target_calls[id(m)] >= 2:
                    continue
                target_calls[id(m)] += 1
            calls += 1
        for u in direct:
            for m in u.methods:
                for _ in range(target_calls[id(m)]):
                    m.stmts.append(("target", u.deps[0].field, rng.choice(["qty", "qty", "1"])))
        # Second-level callers: in units that call no reserve themselves (in the single file, a
        # method beside them).
        seconds = []
        holders = rest[:] if not self.single else direct[:]
        rng.shuffle(holders)
        for i in range(min(sp["second"], len(holders))):
            h = holders[i]
            if self.single:
                callee_unit = h
                callee = rng.choice([m for m in h.methods if m.direct])
                m = Meth(verb(h), "biz", second=True, seed=rng.randint(1, 9))
                m.stmts.append(("self", callee.name))
            else:
                callee_unit = rng.choice(direct)
                callee = rng.choice([m for m in callee_unit.methods if m.direct])
                d = add_dep(h, "unit", callee_unit)
                m = Meth(verb(h), "biz", second=True, seed=rng.randint(1, 9))
                m.stmts.append(("second", d.field, callee.name))
            h.methods.append(m)
            seconds.append(m)
        # Every unit has at least one business method; fill to 2-4.
        for u in units:
            want = rng.randint(2, 4)
            while len([m for m in u.methods if m.kind == "biz"]) < want:
                u.methods.append(Meth(verb(u), "biz", seed=rng.randint(1, 9)))
        # Other uses of Inventory (not reserve): available() in units that hold one.
        avail_units = rng.sample(rest, min(sp["avail"], len(rest))) if rest else []
        for u in avail_units:
            d = add_dep(u, "inventory")
            m = rng.choice([m for m in u.methods if m.kind == "biz" and not m.second])
            m.stmts.append(("avail", d.field))
        # Look-alike calls: half in direct callers (the same methods as the target), half elsewhere.
        for i in range(sp["la_calls"]):
            la = self.lookalikes[i % len(self.lookalikes)]
            u = rng.choice(direct if i % 2 == 0 else (rest or direct))
            d = add_dep(u, "lookalike", la)
            m = rng.choice([m for m in u.methods if m.kind == "biz"])
            m.stmts.append(("la", d.field, rng.choice(["D", "B", "T", "R", "S", "C"]) + str(rng.randint(1, 9)), rng.randint(3, 9)))
        # The audit's Inventory beside the target in some files.
        if self.audit:
            for u in rng.sample([u for u in units if u.name != "Restocker"], sp["audit"]):
                d = add_dep(u, "audit", self.audit)
                m = rng.choice([m for m in u.methods if m.kind == "biz"])
                m.stmts.append(("audit", d.field))
        # The other traps.
        biz = [(u, m) for u in units for m in u.methods if m.kind == "biz"]
        shadowed = set()
        for u, m in rng.sample(biz, min(sp["shadows"], len(biz))):
            if id(m) not in shadowed:
                shadowed.add(id(m))
                m.stmts.append(("shadow", rng.randint(2, 6), rng.randint(1, 3), rng.randint(4, 8)))
        for u in rng.sample(units, max(0, min(len(units), sp["shadows"] // 2))):
            u.reserve_field = True
            m = rng.choice([m for m in u.methods if m.kind == "biz"])
            m.stmts.append(("fieldres",))
        for u, m in rng.sample(biz, min(sp["strings"], len(biz))):
            m.stmts.append(("str", u.history))
        for u, m in rng.sample(biz, min(len(biz), max(1, sp["strings"] // 2))):
            m.stmts.append(("comment", rng.choice([
                "reserve stock before anything is promised",
                "the reserve below must not exceed what is on hand",
                "keep a reserve for walk-in customers",
                "reserve, then confirm: a confirmed line cannot be undone"])))
        if self.config:
            m = rng.choice([m for m in direct[0].methods if m.direct])
            m.stmts.append(("cfg",))
        # Filler, so no two methods read alike.
        for u in units:
            for m in u.methods:
                if m.kind != "biz":
                    continue
                for _ in range(rng.randint(1, 4)):
                    kind = rng.choice(["mul", "cap", "mod", "count", "hist", "prefix"])
                    if kind == "mul":
                        m.stmts.append(("mul", rng.randint(2, 9)))
                    elif kind == "cap":
                        m.stmts.append(("cap", rng.randint(10, 90), rng.randint(1, 5)))
                    elif kind == "mod":
                        m.stmts.append(("mod", rng.randint(7, 97), rng.randint(1, 9)))
                    elif kind == "count":
                        m.stmts.append(("count",))
                    elif kind == "hist":
                        m.stmts.append(("hist",))
                    else:
                        m.stmts.append(("prefix", rng.choice(PREFIXES), rng.randint(1, 9)))
                rng.shuffle(m.stmts)
                # comments first in their method; a shadow local before nothing else reads it.
                m.stmts.sort(key=lambda s: 0 if s[0] == "comment" else 1)
        # Plain methods.
        self.describe_texts = {}
        for u in units:
            area = next((a for a in AREAS if u.name.startswith(a[1])), None)
            what = area[2] if area else "stock"
            tmpl = rng.choice(DESCRIBE)
            text = tmpl.format(n=u.name, does=rng.choice(ROLES)[1], what=what, verb=rng.choice(VERBS))
            u.methods.append(Meth("describe", "describe", text=text))
            u.methods.append(Meth("idle", "idle"))
            u.methods.append(Meth("count", "count"))
        self.direct = direct
        self.seconds = seconds
        self.rng = rng
        self.tests = self.make_tests(sp)

    # What a call of a direct or second-level method with qty 2 reserves.
    def reserves(self, u: Cls, m: Meth, qty: int = 2) -> int:
        n = 0
        for s in m.stmts:
            if s[0] == "target":
                n += qty if s[2] == "qty" else 1
            elif s[0] == "second":
                d = next(d for d in u.deps if d.field == s[1])
                n += self.reserves(d.cls, d.cls.meth(s[2]), qty)
            elif s[0] == "self":
                n += self.reserves(u, u.meth(s[1]), qty)
        return n

    def make_tests(self, sp) -> list[TestFile]:
        rng = random.Random(SEED * 7 + self.rung)
        files = []
        inv_cases = [
            TestCase("reserveHoldsStock", [("inv", "inv", 10), ("reserve", "inv", 4), ("eq_reserved", "inv", 4),
                                           ("eq_available", "inv", 6)]),
            TestCase("reserveFailsBeyondStock", [("inv", "inv", 10), ("reserve_fails", "inv", 11, "cannot reserve"),
                                                 ("eq_reserved", "inv", 0)]),
            TestCase("releaseReturnsStock", [("inv", "inv", 10), ("reserve", "inv", 5), ("release", "inv", 3),
                                             ("eq_reserved", "inv", 2)]),
        ]
        la_cases = []
        for la in self.lookalikes:
            la_cases.append(TestCase(f"{lower1(la.name)}BooksOnce", [("la_new", "b", la), ("la_reserve", "b", la, "K1", 9, True),
                                                                      ("la_reserve", "b", la, "K1", 9, False),
                                                                      ("la_describe", "b", la)]))
        cfg_cases = [TestCase("settingsAreRead", [("eq_cfg", "inventory.reserve.max", 100), ("eq_cfg", "docks.reserve.window", 30)])] if self.config else []
        if self.single:
            files.append(TestFile("shop", "Shop", inv_cases + la_cases + self.unit_cases(self.units, rng), tests_target=True))
            return files
        files.append(TestFile(self.inventory.pkg, "Inventory", inv_cases, tests_target=True))
        files.append(TestFile(self.lookalikes[0].pkg, "Booking", la_cases))
        if cfg_cases:
            files.append(TestFile("config", "Config", cfg_cases))
        areas = []
        for u in self.direct:
            if u.pkg not in areas and u.pkg != "inventory":
                areas.append(u.pkg)
        for pkg in areas[:sp["area_tests"]]:
            us = [u for u in self.units if u.pkg == pkg]
            files.append(TestFile(pkg, cap(pkg), self.unit_cases(us, rng)))
        return files

    def unit_cases(self, us: list[Cls], rng) -> list[TestCase]:
        cases = []
        for u in us:
            for m in u.methods:
                if m.kind != "biz" or not (m.direct or m.second):
                    continue
                steps = [("inv", "inv", 1000)]
                pre = 0
                if rng.random() < 0.4:
                    steps.append(("reserve", "inv", 1))
                    pre = 1
                steps += [("unit", "u", u), ("call", "u", u, m.name, 2), ("eq_reserved", "inv", pre + self.reserves(u, m))]
                cases.append(TestCase(f"{lower1(u.name)}{cap(m.name)}Reserves", steps))
            if "reserve" in u.meth("describe").text:
                cases.append(TestCase(f"{lower1(u.name)}Describes", [("inv", "inv", 0), ("unit", "u", u), ("eq_describe", "u", u.meth("describe").text)]))
        return cases

    # ---------------------------------------------------------------------------- the truths

    def callers(self) -> list[tuple[Cls, Meth]]:
        """Every method in the main sources that reaches Inventory.reserve: the direct callers,
        then the second level."""
        out = [(u, m) for u in self.direct for m in u.methods if m.direct]
        out += [(u, m) for u in self.units for m in u.methods if m.second]
        return out


# ---------------------------------------------------------------------------------- the emitters

class Variant:
    def __init__(self, name: str):
        assert name in VARIANTS, name
        self.name = name
        self.target = "allocate" if name == "rename" else "reserve"
        self.inv_pkg = "stock" if name == "move" else "inventory"
        self.sig = name == "signature"
        self.edit = name == "editask"


class Emitter:
    """One language's files of a model under a variant: {path: text}."""

    def __init__(self, model: Model, variant: Variant):
        self.m = model
        self.v = variant
        self.files: dict[str, str] = {}
        self.uses: dict[str, int] = {}  # file -> calls of the target in it

    def pkg_of(self, c: Cls) -> str:
        if c.kind == "inventory" and not self.m.single:
            return self.v.inv_pkg
        return c.pkg

    def count_use(self, path: str) -> None:
        self.uses[path] = self.uses.get(path, 0) + 1


README = """# shop

A warehouse back office: orders, picking, shipping and the rest, around one stock ledger.

`Inventory` ({inv}) holds the stock on hand of each SKU. Every flow that promises goods to a
customer calls `Inventory.{target}` first, so nothing is promised twice; `Inventory.release`
gives stock back. The audit's `Inventory` (package `audit`) is something else: what a shelf count
found. Docks, budgets, trucks, shifts, racks and credit are booked with their own `reserve`.

Settings live in {cfg}: `inventory.reserve.max` caps one order line.

    {test}
"""


# ------------------------------------------------------------------------------------------- Go

class GoEmitter(Emitter):
    MOD = "example.com/shop"

    def gpkg(self, c: Cls) -> str:
        return "shop" if self.m.single else self.pkg_of(c)

    def path(self, c: Cls) -> str:
        if self.m.single:
            return "shop.go"
        return f"{self.pkg_of(c)}/{snake(c.name)}.go"

    def T(self) -> str:
        return cap(self.v.target)

    def imp(self, p: str) -> str:
        return self.MOD if self.m.single else f"{self.MOD}/{p}"

    def qual(self, c: Cls, here: str, imports: set) -> str:
        p = self.gpkg(c)
        if p == here:
            return {"sku": "SKU"}.get(c.kind, c.name)
        imports.add(self.imp(p))
        name = {"sku": "SKU"}.get(c.kind, c.name)
        return f"{p}.{name}"

    def ctor(self, c: Cls, here: str, imports: set) -> str:
        p = self.gpkg(c)
        if c.kind == "inventory":
            name = "NewInventory" if self.m.single else "New"
        else:
            name = "New" + c.name
        if p == here:
            return name
        imports.add(self.imp(p))
        return f"{p}.{name}"

    @staticmethod
    def header(pkg: str, imports: set, doc: str = "") -> str:
        std = sorted(i for i in imports if "." not in i.split("/")[0])
        mod = sorted(i for i in imports if "." in i.split("/")[0])
        out = (doc + "\n" if doc else "") + f"package {pkg}\n"
        if imports:
            groups = [g for g in (std, mod) if g]
            out += "\nimport (\n" + "\n\n".join("\n".join(f'\t"{i}"' for i in g) for g in groups) + "\n)\n"
        return out

    def emit(self) -> dict[str, str]:
        m = self.m
        if m.single:
            imports: set = set()
            body = "".join(self.cls_text(c, "shop", imports, "shop.go") for c in m.classes)
            self.files["shop.go"] = self.header("shop", imports, "// Package shop is a warehouse back office in one file.") + body
        else:
            for c in m.classes:
                here = self.gpkg(c)
                imports: set = set()
                p = self.path(c)
                body = self.cls_text(c, here, imports, p)
                doc = f"// Package {here} is {self.pkg_doc(c)}." if c.kind in ("inventory", "sku") or c is m.units[0] else ""
                self.files[p] = self.header(here, imports, doc) + body
            if m.config:
                self.files["config/defaults.json"] = json.dumps({"inventory.reserve.max": 100, "docks.reserve.window": 30,
                                                                 "orders.batch.size": 25}, indent=2) + "\n"
        self.files["go.mod"] = f"module {self.MOD}\n\ngo 1.24\n"
        self.files["README.md"] = README.format(inv=f"package `{'shop' if m.single else self.v.inv_pkg}`", target=self.v.target,
                                                cfg="`config/defaults.json`", test="go test ./...")
        for tf in m.tests:
            self.test_file(tf)
        return self.files

    def pkg_doc(self, c: Cls) -> str:
        return {"inventory": "the stock ledger", "sku": "what the shop sells"}.get(c.kind, "part of the shop")

    def cls_text(self, c: Cls, here: str, imports: set, path: str) -> str:
        k = c.kind
        if k == "sku":
            return "\n// SKU is a stock-keeping unit's code.\ntype SKU string\n"
        if k == "inventory":
            return self.inventory_text(here, imports)
        if k == "lookalike":
            imports.add("fmt")
            r = lower1(c.name)[0]
            return f"""
// {c.name} {c.doc}.
type {c.name} struct {{
\ttaken map[string]bool
}}

// New{c.name} returns an empty {c.name}.
func New{c.name}() *{c.name} {{
\treturn &{c.name}{{taken: map[string]bool{{}}}}
}}

// Reserve books key for n; it answers false when that booking is already reserved.
func ({r} *{c.name}) Reserve(key string, n int) bool {{
\tk := fmt.Sprintf("%s/%d", key, n)
\tif {r}.taken[k] {{
\t\treturn false
\t}}
\t{r}.taken[k] = true
\treturn true
}}

// Taken is how many bookings are held.
func ({r} *{c.name}) Taken() int {{
\treturn len({r}.taken)
}}

// Describe says what is booked.
func ({r} *{c.name}) Describe() string {{
\treturn fmt.Sprintf("{c.name}: %d reserved", len({r}.taken))
}}
"""
        if k == "audit":
            return """
// Inventory is what a shelf audit counted, by SKU code. It is not the stock ledger (package
// inventory): nothing is reserved here.
type Inventory struct {
\tcounted map[string]int
}

// NewInventory returns an empty count.
func NewInventory() *Inventory {
\treturn &Inventory{counted: map[string]int{}}
}

// Record adds qty to what was counted of code.
func (a *Inventory) Record(code string, qty int) {
\ta.counted[code] += qty
}

// Count is what was counted of code.
func (a *Inventory) Count(code string) int {
\treturn a.counted[code]
}
"""
        if k == "config":
            imports.update({"embed", "encoding/json"})
            return """
//go:embed defaults.json
var defaults []byte

var _ embed.FS

// Int returns the integer setting key, or 0 when it is not set.
func Int(key string) int {
\tvar m map[string]int
\tif err := json.Unmarshal(defaults, &m); err != nil {
\t\tpanic(err)
\t}
\treturn m[key]
}
"""
        return self.unit_text(c, here, imports, path)

    def inventory_text(self, here: str, imports: set) -> str:
        imports.add("fmt")
        sku = self.qual(self.m.sku, here, imports)
        new = "NewInventory" if self.m.single else "New"
        T = self.T()
        sig = ", reason string" if self.v.sig else ""
        edit = ("\tif qty <= 0 {\n\t\treturn fmt.Errorf(\"inventory: quantity %d of %s is not positive\", qty, sku)\n\t}\n"
                if self.v.edit else "")
        last_field = "\tlast   string\n" if self.v.sig else ""
        last_set = "\ti.last = reason\n" if self.v.sig else ""
        last_meth = (f"\n// LastReason is the reason given with the latest reservation, empty before any.\n"
                     f"func (i *Inventory) LastReason() string {{\n\treturn i.last\n}}\n") if self.v.sig else ""
        return f"""
// Inventory holds the stock on hand of each SKU and how much of it orders have reserved.
type Inventory struct {{
\tonHand map[{sku}]int
\theld   map[{sku}]int
{last_field}}}

// {new} returns an empty Inventory.
func {new}() *Inventory {{
\treturn &Inventory{{onHand: map[{sku}]int{{}}, held: map[{sku}]int{{}}}}
}}

// Receive adds qty units of sku to the stock on hand.
func (i *Inventory) Receive(sku {sku}, qty int) {{
\ti.onHand[sku] += qty
}}

// {T} holds qty units of sku for an order; it fails when fewer are available.
func (i *Inventory) {T}(sku {sku}, qty int{sig}) error {{
{edit}\tif avail := i.Available(sku); qty > avail {{
\t\treturn fmt.Errorf("inventory: cannot reserve %d of %s, %d available", qty, sku, avail)
\t}}
\ti.held[sku] += qty
{last_set}\treturn nil
}}

// Release gives back up to qty reserved units of sku.
func (i *Inventory) Release(sku {sku}, qty int) {{
\ti.held[sku] -= min(qty, i.held[sku])
}}

// Available is what is on hand and not reserved.
func (i *Inventory) Available(sku {sku}) int {{
\treturn i.onHand[sku] - i.held[sku]
}}

// Reserved is what orders hold of sku.
func (i *Inventory) Reserved(sku {sku}) int {{
\treturn i.held[sku]
}}
{last_meth}"""

    def dep_type(self, d: Dep, here: str, imports: set) -> str:
        if d.kind == "inventory":
            return "*" + self.qual(self.m.inventory, here, imports)
        return "*" + self.qual(d.cls, here, imports)

    def unit_text(self, c: Cls, here: str, imports: set, path: str) -> str:
        r = lower1(c.name)[0]
        sku = self.qual(self.m.sku, here, imports)
        fields = [(d.field, self.dep_type(d, here, imports)) for d in c.deps]
        fields += [(c.counter, "int"), (c.history, "[]string")]
        if c.reserve_field:
            fields.append(("reserve", "int"))
        w = max(len(f) for f, _ in fields)
        out = f"\n// {c.name} {c.doc}.\ntype {c.name} struct {{\n"
        out += "".join(f"\t{f.ljust(w)} {t}\n" for f, t in fields) + "}\n"
        params = ", ".join(f"{d.field} {self.dep_type(d, here, imports)}" for d in c.deps)
        init = ", ".join(f"{d.field}: {d.field}" for d in c.deps)
        out += f"\n// New{c.name} returns a {c.name}.\nfunc New{c.name}({params}) *{c.name} {{\n\treturn &{c.name}{{{init}}}\n}}\n"
        for m in c.methods:
            out += self.method_text(c, m, r, sku, here, imports, path)
        return out

    def method_text(self, c: Cls, m: Meth, r: str, sku: str, here: str, imports: set, path: str) -> str:
        M = cap(m.name)
        if m.kind == "describe":
            return f"\n// Describe says what a {c.name} does.\nfunc ({r} *{c.name}) Describe() string {{\n\treturn {json.dumps(m.text)}\n}}\n"
        if m.kind == "idle":
            return f"\n// Idle is true before any work.\nfunc ({r} *{c.name}) Idle() bool {{\n\treturn {r}.{c.counter} == 0\n}}\n"
        if m.kind == "count":
            return f"\n// Count is how many entries the {c.history} holds.\nfunc ({r} *{c.name}) Count() int {{\n\treturn len({r}.{c.history})\n}}\n"
        reason = ", reason string" if (self.v.sig and m.direct) else ""
        lines = [f"total := {m.seed}"]
        k = 0
        for s in m.stmts:
            t = s[0]
            if t == "comment":
                lines.append(f"// {s[1]}")
            elif t == "mul":
                lines.append(f"total += qty * {s[1]}")
            elif t == "cap":
                lines += [f"if qty > {s[1]} {{", f"\ttotal -= {s[2]}", "}"]
            elif t == "mod":
                lines.append(f"total = total%{s[1]} + {s[2]}")
            elif t == "count":
                lines.append(f"{r}.{c.counter} += qty")
            elif t == "hist":
                lines.append(f"{r}.{c.history} = append({r}.{c.history}, string(sku))")
            elif t == "prefix":
                imports.add("strings")
                lines += [f'if strings.HasPrefix(string(sku), "{s[1]}") {{', f"\ttotal += {s[2]}", "}"]
            elif t == "la":
                lines += [f'if {r}.{s[1]}.Reserve("{s[2]}", qty%{s[3]}) {{', "\ttotal++", "}"]
            elif t == "shadow":
                lines += [f"reserve := {s[2]}", f"if qty > {s[1]} {{", f"\treserve = {s[3]}", "}", "total += reserve"]
            elif t == "fieldres":
                lines.append(f"{r}.reserve += qty")
            elif t == "str":
                lines.append(f'{r}.{c.history} = append({r}.{c.history}, "reserve noted for "+string(sku))')
            elif t == "target":
                arg = ", reason" if self.v.sig else ""
                lines += [f"if err := {r}.{s[1]}.{self.T()}(sku, {s[2]}{arg}); err != nil {{", "\treturn 0, err", "}"]
                self.count_use(path)
            elif t in ("second", "self"):
                k += 1
                arg = ', "auto"' if self.v.sig else ""
                callee = f"{r}.{s[1]}.{cap(s[2])}" if t == "second" else f"{r}.{cap(s[1])}"
                lines += [f"n{k}, err := {callee}(sku, qty{arg})", "if err != nil {", "\treturn 0, err", "}", f"total += n{k}"]
            elif t == "audit":
                lines.append(f"{r}.{s[1]}.Record(string(sku), qty)")
            elif t == "avail":
                lines.append(f"total += {r}.{s[1]}.Available(sku)")
            elif t == "cfg":
                q = "config" if here != "config" else ""
                imports.add(f"{self.MOD}/config")
                lines.append(f'total += {q}.Int("inventory.reserve.max") / 10')
        body = "".join(f"\t{ln}\n" for ln in lines)
        doc = f"// {M} {'books' if m.direct else 'works out'} the {m.name} of qty units of sku."
        return f"\n{doc}\nfunc ({r} *{c.name}) {M}(sku {sku}, qty int{reason}) (int, error) {{\n{body}\treturn total, nil\n}}\n"

    # ----------------------------------------------------------------------------- tests

    def test_file(self, tf: TestFile, hidden: bool = False, path: str | None = None) -> str:
        m = self.m
        if m.single:
            pkg, here = "shop_test", "shop_test"
        else:
            pkg_dir = self.v.inv_pkg if tf.tests_target else tf.pkg
            pkg = f"{pkg_dir}_test"
            here = pkg
        imports: set = {"testing"}
        body = ""
        for case in tf.cases:
            body += f"\nfunc Test{cap(case.name)}(t *testing.T) {{\n" + "".join(f"\t{ln}\n" for ln in self.steps(case.steps, here, imports)) + "}\n"
        text = self.header(pkg, imports) + body
        if path is None:
            if m.single:
                path = "shop_test.go"
            else:
                path = f"{self.v.inv_pkg if tf.tests_target else tf.pkg}/{snake(tf.name)}_test.go"
        self.files[path] = text
        return path

    def steps(self, steps: list, here: str, imports: set) -> list[str]:
        out = []
        made_sku = False
        T = self.T()
        for s in steps:
            t = s[0]
            if t == "inv":
                out.append(f"{s[1]} := {self.ctor(self.m.inventory, here, imports)}()")
                if not made_sku:
                    out.append(f'sku := {self.qual(self.m.sku, here, imports)}("{SKU}")')
                    made_sku = True
                if s[2]:
                    out.append(f"{s[1]}.Receive(sku, {s[2]})")
                else:
                    out += [f"_ = {s[1]}", "_ = sku"]
            elif t == "reserve":
                arg = ', "test"' if self.v.sig else ""
                out += [f"if err := {s[1]}.{T}(sku, {s[2]}{arg}); err != nil {{", "\tt.Fatal(err)", "}"]
            elif t == "reserve_reason":
                out += [f'if err := {s[1]}.{T}(sku, {s[2]}, "{s[3]}"); err != nil {{', "\tt.Fatal(err)", "}"]
            elif t == "reserve_fails":
                imports.add("strings")
                arg = ', "test"' if self.v.sig else ""
                out += [f"if err := {s[1]}.{T}(sku, {s[2]}{arg}); err == nil || !strings.Contains(err.Error(), {json.dumps(s[3])}) {{",
                        f'\tt.Fatalf("{T}(%d) = %v, want an error saying %q", {s[2]}, err, {json.dumps(s[3])})', "}"]
            elif t == "reserve_refused":
                out += [f"if err := {s[1]}.{T}(sku, {s[2]}); err == nil {{", f'\tt.Fatalf("{T}(%d) succeeded", {s[2]})', "}"]
            elif t == "release":
                out.append(f"{s[1]}.Release(sku, {s[2]})")
            elif t == "eq_reserved":
                out += [f"if got := {s[1]}.Reserved(sku); got != {s[2]} {{", f'\tt.Fatalf("reserved %d, want {s[2]}", got)', "}"]
            elif t == "eq_available":
                out += [f"if got := {s[1]}.Available(sku); got != {s[2]} {{", f'\tt.Fatalf("available %d, want {s[2]}", got)', "}"]
            elif t == "eq_last":
                out += [f"if got := {s[1]}.LastReason(); got != {json.dumps(s[2])} {{", f'\tt.Fatalf("last reason %q, want %q", got, {json.dumps(s[2])})', "}"]
            elif t == "unit":
                out.append(f"{s[1]} := {self.construct(s[2], here, imports)}")
            elif t == "call":
                arg = f', "{s[5]}"' if len(s) > 5 else (', "test"' if self.v.sig and s[2].meth(s[3]).direct else "")
                out += [f"if _, err := {s[1]}.{cap(s[3])}(sku, {s[4]}{arg}); err != nil {{", "\tt.Fatal(err)", "}"]
            elif t == "eq_describe":
                out += [f"if got := {s[1]}.Describe(); got != {json.dumps(s[2])} {{", f"\tt.Fatalf(\"describe %q\", got)", "}"]
            elif t == "la_new":
                out.append(f"{s[1]} := {self.ctor(s[2], here, imports)}()")
            elif t == "la_reserve":
                neg = "!" if s[5] else ""
                out += [f'if {neg}{s[1]}.Reserve("{s[3]}", {s[4]}) {{', f'\tt.Fatal("Reserve({s[3]}, {s[4]}): want {str(s[5]).lower()}")', "}"]
            elif t == "la_describe":
                imports.add("strings")
                out += [f'if got := {s[1]}.Describe(); !strings.Contains(got, "reserved") {{', '\tt.Fatalf("describe %q", got)', "}"]
            elif t == "eq_cfg":
                cfg = self.qual_pkg("config", here, imports)
                out += [f'if got := {cfg}Int("{s[1]}"); got != {s[2]} {{', f'\tt.Fatalf("{s[1]} = %d, want {s[2]}", got)', "}"]
            elif t == "no_method":
                imports.add("reflect")
                out += [f'if _, ok := reflect.TypeOf({s[1]}).MethodByName("{cap(s[2])}"); ok {{', f'\tt.Fatal("Inventory still has {cap(s[2])}")', "}"]
            elif t == "has_method":
                imports.add("reflect")
                out += [f'if _, ok := reflect.TypeOf({s[1]}).MethodByName("{cap(s[2])}"); !ok {{', f'\tt.Fatal("no {cap(s[2])}")', "}"]
        return out

    def qual_pkg(self, pkg: str, here: str, imports: set) -> str:
        if self.m.single:
            return ""
        imports.add(f"{self.MOD}/{pkg}")
        return f"{pkg}."

    def construct(self, c: Cls, here: str, imports: set, inv: str = "inv") -> str:
        args = []
        for d in c.deps:
            if d.kind == "inventory":
                args.append(inv)
            elif d.kind in ("lookalike", "audit"):
                args.append(f"{self.ctor(d.cls, here, imports)}()")
            else:
                args.append(self.construct(d.cls, here, imports, inv))
        return f"{self.ctor(c, here, imports)}({', '.join(args)})"


# ----------------------------------------------------------------------------------------- Java

class JavaEmitter(Emitter):
    BASE = "com.acme.shop"

    def jpkg(self, c: Cls) -> str:
        return self.BASE if self.m.single else f"{self.BASE}.{self.pkg_of(c)}"

    def path(self, c: Cls) -> str:
        if self.m.single:
            return "src/main/java/com/acme/shop/Shop.java"
        return f"src/main/java/com/acme/shop/{self.pkg_of(c)}/{c.name}.java"

    def ref(self, c: Cls, here: str, imports: set, uses_target: bool) -> str:
        """The name a file uses for c: imported, or qualified where the simple name is taken."""
        p = self.jpkg(c)
        if p == here:
            return c.name
        if c.kind == "audit" and (uses_target or here.endswith(".inventory") or here.endswith(".stock")):
            return f"{p}.{c.name}"
        imports.add(f"{p}.{c.name}")
        return c.name

    def emit(self) -> dict[str, str]:
        m = self.m
        if m.single:
            imports: set = {"java.util.ArrayList", "java.util.HashMap", "java.util.HashSet", "java.util.List", "java.util.Map", "java.util.Set"}
            p = self.path(m.inventory)
            body = "".join(self.cls_text(c, self.BASE, imports, p, public=False) for c in m.classes)
            self.files[p] = self.header(self.BASE, imports) + body
        else:
            for c in m.classes:
                here = self.jpkg(c)
                imports: set = set()
                p = self.path(c)
                body = self.cls_text(c, here, imports, p, public=True)
                self.files[p] = self.header(here, imports) + body
            if m.config:
                self.files["src/main/resources/shop.properties"] = ("# The shop's settings (config.Config reads them)\n"
                                                                     "inventory.reserve.max=100\ndocks.reserve.window=30\norders.batch.size=25\n")
        self.files["pom.xml"] = POM
        self.files["jk.toml"] = JK_TOML
        self.files["README.md"] = README.format(inv=f"`{self.jpkg(m.inventory)}`", target=self.v.target,
                                                cfg="`src/main/resources/shop.properties`", test="mvn test")
        for tf in m.tests:
            self.test_file(tf)
        return self.files

    @staticmethod
    def header(pkg: str, imports: set, static: tuple = ()) -> str:
        out = f"package {pkg};\n\n"
        if static:
            out += "".join(f"import static {s};\n" for s in static) + "\n"
        if imports:
            out += "".join(f"import {i};\n" for i in sorted(imports)) + "\n"
        return out

    def cls_text(self, c: Cls, here: str, imports: set, path: str, public: bool) -> str:
        pub = "public " if public else ""
        k = c.kind
        if k == "sku":
            return f"/** A stock-keeping unit, by its code. */\n{pub}record Sku(String code) {{\n}}\n\n"
        if k == "inventory":
            return self.inventory_text(here, imports, pub)
        if k == "lookalike":
            imports.update({"java.util.HashSet", "java.util.Set"})
            return f"""/** {cap(c.doc)}. */
{pub}class {c.name} {{
    private final Set<String> taken = new HashSet<>();

    /** Books key for n; false when that booking is already reserved. */
    public boolean reserve(String key, int n) {{
        return taken.add(key + "/" + n);
    }}

    /** How many bookings are held. */
    public int taken() {{
        return taken.size();
    }}

    public String describe() {{
        return "{c.name}: " + taken.size() + " reserved";
    }}
}}

"""
        if k == "audit":
            imports.update({"java.util.HashMap", "java.util.Map"})
            return f"""/**
 * What a shelf audit counted, by SKU code. Not the stock ledger
 * ({self.BASE}.{self.v.inv_pkg}.Inventory): nothing is reserved here.
 */
{pub}class Inventory {{
    private final Map<String, Integer> counted = new HashMap<>();

    public void record(String code, int qty) {{
        counted.merge(code, qty, Integer::sum);
    }}

    public int count(String code) {{
        return counted.getOrDefault(code, 0);
    }}
}}

"""
        if k == "config":
            imports.update({"java.io.IOException", "java.io.InputStream", "java.io.UncheckedIOException", "java.util.Properties"})
            return f"""/** The shop's settings, read from shop.properties on the class path. */
{pub}final class Config {{
    private static final Properties SETTINGS = load();

    private Config() {{
    }}

    private static Properties load() {{
        Properties p = new Properties();
        try (InputStream in = Config.class.getResourceAsStream("/shop.properties")) {{
            p.load(in);
        }} catch (IOException e) {{
            throw new UncheckedIOException(e);
        }}
        return p;
    }}

    /** The integer setting key, or 0 when it is not set. */
    public static int intValue(String key) {{
        return Integer.parseInt(SETTINGS.getProperty(key, "0"));
    }}
}}

"""
        return self.unit_text(c, here, imports, path, pub)

    def inventory_text(self, here: str, imports: set, pub: str) -> str:
        imports.update({"java.util.HashMap", "java.util.Map"})
        sku = self.ref(self.m.sku, here, imports, True)
        T = self.v.target
        sig = ", String reason" if self.v.sig else ""
        edit = ("        if (qty <= 0) {\n            throw new IllegalArgumentException(\"quantity \" + qty + \" of \" + sku.code() + \" is not positive\");\n        }\n"
                if self.v.edit else "")
        last_field = "    private String last = \"\";\n" if self.v.sig else ""
        last_set = "        last = reason;\n" if self.v.sig else ""
        last_meth = ("\n    /** The reason given with the latest reservation, empty before any. */\n"
                     "    public String lastReason() {\n        return last;\n    }\n") if self.v.sig else ""
        return f"""/** The stock on hand of each SKU and how much of it orders have reserved. */
{pub}class Inventory {{
    private final Map<{sku}, Integer> onHand = new HashMap<>();
    private final Map<{sku}, Integer> held = new HashMap<>();
{last_field}
    /** Adds qty units of sku to the stock on hand. */
    public void receive({sku} sku, int qty) {{
        onHand.merge(sku, qty, Integer::sum);
    }}

    /** Holds qty units of sku for an order; fails when fewer are available. */
    public void {T}({sku} sku, int qty{sig}) {{
{edit}        int avail = available(sku);
        if (qty > avail) {{
            throw new IllegalStateException("cannot reserve " + qty + " of " + sku.code() + ", " + avail + " available");
        }}
        held.merge(sku, qty, Integer::sum);
{last_set}    }}

    /** Gives back up to qty reserved units of sku. */
    public void release({sku} sku, int qty) {{
        held.merge(sku, -Math.min(qty, reserved(sku)), Integer::sum);
    }}

    /** What is on hand and not reserved. */
    public int available({sku} sku) {{
        return onHand.getOrDefault(sku, 0) - reserved(sku);
    }}

    /** What orders hold of sku. */
    public int reserved({sku} sku) {{
        return held.getOrDefault(sku, 0);
    }}
{last_meth}}}

"""

    def dep_type(self, d: Dep, here: str, imports: set, uses_target: bool) -> str:
        if d.kind == "inventory":
            return self.ref(self.m.inventory, here, imports, uses_target)
        return self.ref(d.cls, here, imports, uses_target)

    def unit_text(self, c: Cls, here: str, imports: set, path: str, pub: str) -> str:
        uses_target = any(d.kind == "inventory" for d in c.deps)
        sku = self.ref(self.m.sku, here, imports, uses_target)
        imports.update({"java.util.ArrayList", "java.util.List"})
        types = [(d, self.dep_type(d, here, imports, uses_target)) for d in c.deps]
        out = f"/** {cap(c.doc)}. */\n{pub}class {c.name} {{\n"
        out += "".join(f"    private final {t} {d.field};\n" for d, t in types)
        out += f"    private int {c.counter};\n    private final List<String> {c.history} = new ArrayList<>();\n"
        if c.reserve_field:
            out += "    private int reserve;\n"
        params = ", ".join(f"{t} {d.field}" for d, t in types)
        assigns = "".join(f"        this.{d.field} = {d.field};\n" for d, _ in types)
        out += f"\n    public {c.name}({params}) {{\n{assigns}    }}\n"
        for m in c.methods:
            out += self.method_text(c, m, sku, here, imports, path)
        return out + "}\n\n"

    def method_text(self, c: Cls, m: Meth, sku: str, here: str, imports: set, path: str) -> str:
        if m.kind == "describe":
            return f"\n    public String describe() {{\n        return {json.dumps(m.text)};\n    }}\n"
        if m.kind == "idle":
            return f"\n    public boolean idle() {{\n        return {c.counter} == 0;\n    }}\n"
        if m.kind == "count":
            return f"\n    public int count() {{\n        return {c.history}.size();\n    }}\n"
        reason = ", String reason" if (self.v.sig and m.direct) else ""
        lines = [f"int total = {m.seed};"]
        for s in m.stmts:
            t = s[0]
            if t == "comment":
                lines.append(f"// {cap(s[1])}.")
            elif t == "mul":
                lines.append(f"total += qty * {s[1]};")
            elif t == "cap":
                lines += [f"if (qty > {s[1]}) {{", f"    total -= {s[2]};", "}"]
            elif t == "mod":
                lines.append(f"total = total % {s[1]} + {s[2]};")
            elif t == "count":
                lines.append(f"this.{c.counter} += qty;")
            elif t == "hist":
                lines.append(f"this.{c.history}.add(sku.code());")
            elif t == "prefix":
                lines += [f'if (sku.code().startsWith("{s[1]}")) {{', f"    total += {s[2]};", "}"]
            elif t == "la":
                lines += [f'if (this.{s[1]}.reserve("{s[2]}", qty % {s[3]})) {{', "    total++;", "}"]
            elif t == "shadow":
                lines += [f"int reserve = {s[2]};", f"if (qty > {s[1]}) {{", f"    reserve = {s[3]};", "}", "total += reserve;"]
            elif t == "fieldres":
                lines.append("this.reserve += qty;")
            elif t == "str":
                lines.append(f'this.{c.history}.add("reserve noted for " + sku.code());')
            elif t == "target":
                arg = ", reason" if self.v.sig else ""
                lines.append(f"this.{s[1]}.{self.v.target}(sku, {s[2]}{arg});")
                self.count_use(path)
            elif t == "second":
                arg = ', "auto"' if self.v.sig else ""
                lines.append(f"total += this.{s[1]}.{s[2]}(sku, qty{arg});")
            elif t == "self":
                arg = ', "auto"' if self.v.sig else ""
                lines.append(f"total += {s[1]}(sku, qty{arg});")
            elif t == "audit":
                lines.append(f"this.{s[1]}.record(sku.code(), qty);")
            elif t == "avail":
                lines.append(f"total += this.{s[1]}.available(sku);")
            elif t == "cfg":
                if not self.m.single:
                    imports.add(f"{self.BASE}.config.Config")
                lines.append('total += Config.intValue("inventory.reserve.max") / 10;')
        body = "".join(f"        {ln}\n" for ln in lines)
        doc = f"    /** {'Books' if m.direct else 'Works out'} the {m.name} of qty units of sku. */\n"
        return f"\n{doc}    public int {m.name}({sku} sku, int qty{reason}) {{\n{body}        return total;\n    }}\n"

    # ----------------------------------------------------------------------------- tests

    def test_file(self, tf: TestFile, hidden: bool = False, path: str | None = None, cls_name: str | None = None) -> str:
        m = self.m
        if m.single:
            here = self.BASE
        else:
            here = f"{self.BASE}.{self.v.inv_pkg if tf.tests_target else tf.pkg}"
        name = cls_name or f"{tf.name}Test"
        imports: set = {"org.junit.jupiter.api.Test"}
        body = ""
        for case in tf.cases:
            body += f"\n    @Test\n    void {case.name}() throws Exception {{\n" + "".join(f"        {ln}\n" for ln in self.steps(case.steps, here, imports)) + "    }\n"
        text = self.header(here, imports, ("org.junit.jupiter.api.Assertions.*",)) + f"class {name} {{\n{body}}}\n"
        if path is None:
            path = "src/test/java/" + here.replace(".", "/") + f"/{name}.java"
        self.files[path] = text
        return path

    def steps(self, steps: list, here: str, imports: set) -> list[str]:
        out = []
        made_sku = False
        T = self.v.target
        for s in steps:
            t = s[0]
            if t == "inv":
                inv = self.ref(self.m.inventory, here, imports, True)
                sku = self.ref(self.m.sku, here, imports, True)
                out.append(f"{inv} {s[1]} = new {inv}();")
                if not made_sku:
                    out.append(f'{sku} sku = new {sku}("{SKU}");')
                    made_sku = True
                if s[2]:
                    out.append(f"{s[1]}.receive(sku, {s[2]});")
            elif t == "reserve":
                arg = ', "test"' if self.v.sig else ""
                out.append(f"{s[1]}.{T}(sku, {s[2]}{arg});")
            elif t == "reserve_reason":
                out.append(f'{s[1]}.{T}(sku, {s[2]}, "{s[3]}");')
            elif t == "reserve_fails":
                arg = ', "test"' if self.v.sig else ""
                out += [f"Exception e = assertThrows(RuntimeException.class, () -> {s[1]}.{T}(sku, {s[2]}{arg}));",
                        f"assertTrue(e.getMessage().contains({json.dumps(s[3])}), e.getMessage());"]
            elif t == "reserve_refused":
                out.append(f"assertThrows(RuntimeException.class, () -> {s[1]}.{T}(sku, {s[2]}));")
            elif t == "release":
                out.append(f"{s[1]}.release(sku, {s[2]});")
            elif t == "eq_reserved":
                out.append(f"assertEquals({s[2]}, {s[1]}.reserved(sku));")
            elif t == "eq_available":
                out.append(f"assertEquals({s[2]}, {s[1]}.available(sku));")
            elif t == "eq_last":
                out.append(f"assertEquals({json.dumps(s[2])}, {s[1]}.lastReason());")
            elif t == "unit":
                name = self.ref(s[2], here, imports, True)
                out.append(f"{name} {s[1]} = {self.construct(s[2], here, imports)};")
            elif t == "call":
                arg = f', "{s[5]}"' if len(s) > 5 else (', "test"' if self.v.sig and s[2].meth(s[3]).direct else "")
                out.append(f"{s[1]}.{s[3]}(sku, {s[4]}{arg});")
            elif t == "eq_describe":
                out.append(f"assertEquals({json.dumps(s[2])}, {s[1]}.describe());")
            elif t == "la_new":
                n = self.ref(s[2], here, imports, True)
                out.append(f"{n} {s[1]} = new {n}();")
            elif t == "la_reserve":
                out.append(f'assert{"True" if s[5] else "False"}({s[1]}.reserve("{s[3]}", {s[4]}));')
            elif t == "la_describe":
                out.append(f'assertTrue({s[1]}.describe().contains("reserved"));')
            elif t == "eq_cfg":
                if here != f"{self.BASE}.config":
                    imports.add(f"{self.BASE}.config.Config")
                out.append(f'assertEquals({s[2]}, Config.intValue("{s[1]}"));')
            elif t == "no_method":
                out += [f'for (java.lang.reflect.Method m : {s[1]}.getClass().getMethods()) {{',
                        f'    assertNotEquals("{s[2]}", m.getName(), "Inventory still has {s[2]}");', "}"]
            elif t == "has_method":
                out.append(f'assertNotNull({s[1]}.getClass().getMethod("{s[2]}", String.class, int.class));')
            elif t == "class_gone":
                out.append(f'assertThrows(ClassNotFoundException.class, () -> Class.forName("{s[1]}"));')
        return out

    def construct(self, c: Cls, here: str, imports: set, inv: str = "inv") -> str:
        args = []
        for d in c.deps:
            if d.kind == "inventory":
                args.append(inv)
            elif d.kind in ("lookalike", "audit"):
                args.append(f"new {self.ref(d.cls, here, imports, True)}()")
            else:
                args.append(self.construct(d.cls, here, imports, inv))
        return f"new {self.ref(c, here, imports, True)}({', '.join(args)})"


POM = """<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"
         xsi:schemaLocation="http://maven.apache.org/POM/4.0.0 https://maven.apache.org/xsd/maven-4.0.0.xsd">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.acme</groupId>
  <artifactId>shop</artifactId>
  <version>0.1.0</version>

  <properties>
    <maven.compiler.release>25</maven.compiler.release>
    <project.build.sourceEncoding>UTF-8</project.build.sourceEncoding>
  </properties>

  <dependencies>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>5.14.4</version>
      <scope>test</scope>
    </dependency>
  </dependencies>

  <build>
    <plugins>
      <plugin>
        <artifactId>maven-resources-plugin</artifactId>
        <version>3.5.0</version>
      </plugin>
      <plugin>
        <artifactId>maven-compiler-plugin</artifactId>
        <version>3.16.0</version>
      </plugin>
      <plugin>
        <artifactId>maven-surefire-plugin</artifactId>
        <version>3.6.0</version>
      </plugin>
    </plugins>
  </build>
</project>
"""

JK_TOML = """name    = "shop"
version = "0.1.0"

[java]
group   = "com.acme"
version = 25

[java.test-dependencies]
junit-jupiter = "5.14.4"
"""


# ------------------------------------------------------------------------------------ TypeScript

class TsEmitter(Emitter):
    def mod(self, c: Cls) -> str:
        """A class's module path from the root."""
        if self.m.single:
            return "src/shop.ts"
        if c.kind == "config":
            return "src/config/Config.ts"
        return f"src/{self.pkg_of(c)}/{c.name}.ts"

    @staticmethod
    def rel(frm: str, to: str) -> str:
        a = frm.split("/")[:-1]
        b = to.split("/")
        i = 0
        while i < min(len(a), len(b) - 1) and a[i] == b[i]:
            i += 1
        up = len(a) - i
        r = "/".join([".."] * up + b[i:])
        return r if up else "./" + r

    def emit(self) -> dict[str, str]:
        m = self.m
        if m.single:
            p = "src/shop.ts"
            imps: dict = {}
            body = "".join(self.cls_text(c, p, imps) for c in m.classes)
            self.files[p] = self.header(p, imps) + body
        else:
            for c in m.classes:
                p = self.mod(c)
                imps: dict = {}
                body = self.cls_text(c, p, imps)
                self.files[p] = self.header(p, imps) + body
            if m.config:
                self.files["config/defaults.json"] = json.dumps({"inventory.reserve.max": 100, "docks.reserve.window": 30,
                                                                 "orders.batch.size": 25}, indent=2) + "\n"
        self.files["package.json"] = json.dumps({"name": "shop", "version": "0.1.0", "private": True, "type": "module",
                                                 "scripts": {"typecheck": "tsc --noEmit", "test": "node --test"},
                                                 "devDependencies": {"@types/node": "25.9.13", "typescript": "5.9.3"}}, indent=2) + "\n"
        self.files["package-lock.json"] = package_lock()
        self.files["tsconfig.json"] = TSCONFIG
        self.files["README.md"] = README.format(inv=f"`{self.mod(m.inventory)}`", target=self.v.target,
                                                cfg="`config/defaults.json`", test="npm run typecheck && npm test")
        for tf in m.tests:
            self.test_file(tf)
        return self.files

    def header(self, path: str, imps: dict) -> str:
        """imps: module path -> {name: (alias, type_only)}"""
        out = ""
        for mod in sorted(imps):
            names = imps[mod]
            if mod.startswith("node:"):
                spec = mod
            else:
                spec = self.rel(path, mod)
            all_types = all(t for _, t in names.values())
            parts = []
            for n in sorted(names):
                alias, t = names[n]
                s = n if alias == n else f"{n} as {alias}"
                if t and not all_types:
                    s = "type " + s
                parts.append(s)
            kw = "import type" if all_types else "import"
            out += f'{kw} {{ {", ".join(parts)} }} from "{spec}";\n'
        return out + ("\n" if out else "")

    def use(self, c: Cls, path: str, imps: dict, type_only: bool, alias: str | None = None) -> str:
        mod = self.mod(c)
        if mod == path:
            return c.name
        name = c.name
        a = alias or name
        prev = imps.setdefault(mod, {}).get(name)
        imps[mod][name] = (a, type_only and (prev is None or prev[1]))
        return a

    def ref(self, c: Cls, path: str, imps: dict, type_only: bool, uses_target: bool) -> str:
        if c.kind == "audit" and uses_target:
            return self.use(c, path, imps, type_only, "AuditInventory")
        return self.use(c, path, imps, type_only)

    def cls_text(self, c: Cls, path: str, imps: dict) -> str:
        k = c.kind
        if k == "sku":
            return ("/** A stock-keeping unit, by its code. */\nexport class Sku {\n  readonly code: string;\n\n"
                    "  constructor(code: string) {\n    this.code = code;\n  }\n}\n\n")
        if k == "inventory":
            return self.inventory_text(path, imps)
        if k == "lookalike":
            return f"""/** {cap(c.doc)}. */
export class {c.name} {{
  private readonly booked = new Set<string>();

  /** Books key for n; false when that booking is already reserved. */
  reserve(key: string, n: number): boolean {{
    const k = `${{key}}/${{n}}`;
    if (this.booked.has(k)) {{
      return false;
    }}
    this.booked.add(k);
    return true;
  }}

  /** How many bookings are held. */
  taken(): number {{
    return this.booked.size;
  }}

  describe(): string {{
    return `{c.name}: ${{this.booked.size}} reserved`;
  }}
}}

"""
        if k == "audit":
            return f"""/**
 * What a shelf audit counted, by SKU code. Not the stock ledger
 * (src/{self.v.inv_pkg}/Inventory.ts): nothing is reserved here.
 */
export class Inventory {{
  private readonly counted = new Map<string, number>();

  record(code: string, qty: number): void {{
    this.counted.set(code, (this.counted.get(code) ?? 0) + qty);
  }}

  count(code: string): number {{
    return this.counted.get(code) ?? 0;
  }}
}}

"""
        if k == "config":
            imps.setdefault("node:fs", {})["readFileSync"] = ("readFileSync", False)
            return """/** The shop's settings, read from config/defaults.json. */
const settings: Record<string, number> = JSON.parse(
  readFileSync(new URL("../../config/defaults.json", import.meta.url), "utf8"),
);

/** The integer setting key, or 0 when it is not set. */
export function intValue(key: string): number {
  return settings[key] ?? 0;
}
"""
        return self.unit_text(c, path, imps)

    def inventory_text(self, path: str, imps: dict) -> str:
        sku = self.use(self.m.sku, path, imps, True)
        T = self.v.target
        sig = ", reason: string" if self.v.sig else ""
        edit = ("    if (qty <= 0) {\n      throw new RangeError(`quantity ${qty} of ${sku.code} is not positive`);\n    }\n"
                if self.v.edit else "")
        last_field = '  private last = "";\n' if self.v.sig else ""
        last_set = "    this.last = reason;\n" if self.v.sig else ""
        last_meth = ("\n  /** The reason given with the latest reservation, empty before any. */\n"
                     "  lastReason(): string {\n    return this.last;\n  }\n") if self.v.sig else ""
        return f"""/** The stock on hand of each SKU and how much of it orders have reserved. */
export class Inventory {{
  private readonly onHand = new Map<string, number>();
  private readonly held = new Map<string, number>();
{last_field}
  /** Adds qty units of sku to the stock on hand. */
  receive(sku: {sku}, qty: number): void {{
    this.onHand.set(sku.code, (this.onHand.get(sku.code) ?? 0) + qty);
  }}

  /** Holds qty units of sku for an order; fails when fewer are available. */
  {T}(sku: {sku}, qty: number{sig}): void {{
{edit}    const avail = this.available(sku);
    if (qty > avail) {{
      throw new Error(`cannot reserve ${{qty}} of ${{sku.code}}, ${{avail}} available`);
    }}
    this.held.set(sku.code, this.reserved(sku) + qty);
{last_set}  }}

  /** Gives back up to qty reserved units of sku. */
  release(sku: {sku}, qty: number): void {{
    this.held.set(sku.code, this.reserved(sku) - Math.min(qty, this.reserved(sku)));
  }}

  /** What is on hand and not reserved. */
  available(sku: {sku}): number {{
    return (this.onHand.get(sku.code) ?? 0) - this.reserved(sku);
  }}

  /** What orders hold of sku. */
  reserved(sku: {sku}): number {{
    return this.held.get(sku.code) ?? 0;
  }}
{last_meth}}}

"""

    def unit_text(self, c: Cls, path: str, imps: dict) -> str:
        uses_target = any(d.kind == "inventory" for d in c.deps)
        sku = self.use(self.m.sku, path, imps, True)
        types = []
        for d in c.deps:
            cls = self.m.inventory if d.kind == "inventory" else d.cls
            types.append((d, self.ref(cls, path, imps, True, uses_target)))
        out = f"/** {cap(c.doc)}. */\nexport class {c.name} {{\n"
        out += "".join(f"  private readonly {d.field}: {t};\n" for d, t in types)
        out += f"  private {c.counter} = 0;\n  private readonly {c.history}: string[] = [];\n"
        if c.reserve_field:
            out += "  private reserve = 0;\n"
        params = ", ".join(f"{d.field}: {t}" for d, t in types)
        assigns = "".join(f"    this.{d.field} = {d.field};\n" for d, _ in types)
        out += f"\n  constructor({params}) {{\n{assigns}  }}\n"
        for m in c.methods:
            out += self.method_text(c, m, sku, path, imps)
        return out + "}\n\n"

    def method_text(self, c: Cls, m: Meth, sku: str, path: str, imps: dict) -> str:
        if m.kind == "describe":
            return f"\n  describe(): string {{\n    return {json.dumps(m.text)};\n  }}\n"
        if m.kind == "idle":
            return f"\n  idle(): boolean {{\n    return this.{c.counter} === 0;\n  }}\n"
        if m.kind == "count":
            return f"\n  count(): number {{\n    return this.{c.history}.length;\n  }}\n"
        reason = ", reason: string" if (self.v.sig and m.direct) else ""
        lines = [f"let total = {m.seed};"]
        for s in m.stmts:
            t = s[0]
            if t == "comment":
                lines.append(f"// {cap(s[1])}.")
            elif t == "mul":
                lines.append(f"total += qty * {s[1]};")
            elif t == "cap":
                lines += [f"if (qty > {s[1]}) {{", f"  total -= {s[2]};", "}"]
            elif t == "mod":
                lines.append(f"total = (total % {s[1]}) + {s[2]};")
            elif t == "count":
                lines.append(f"this.{c.counter} += qty;")
            elif t == "hist":
                lines.append(f"this.{c.history}.push(sku.code);")
            elif t == "prefix":
                lines += [f'if (sku.code.startsWith("{s[1]}")) {{', f"  total += {s[2]};", "}"]
            elif t == "la":
                lines += [f'if (this.{s[1]}.reserve("{s[2]}", qty % {s[3]})) {{', "  total++;", "}"]
            elif t == "shadow":
                lines += [f"let reserve = {s[2]};", f"if (qty > {s[1]}) {{", f"  reserve = {s[3]};", "}", "total += reserve;"]
            elif t == "fieldres":
                lines.append("this.reserve += qty;")
            elif t == "str":
                lines.append(f'this.{c.history}.push("reserve noted for " + sku.code);')
            elif t == "target":
                arg = ", reason" if self.v.sig else ""
                lines.append(f"this.{s[1]}.{self.v.target}(sku, {s[2]}{arg});")
                self.count_use(path)
            elif t == "second":
                arg = ', "auto"' if self.v.sig else ""
                lines.append(f"total += this.{s[1]}.{s[2]}(sku, qty{arg});")
            elif t == "self":
                arg = ', "auto"' if self.v.sig else ""
                lines.append(f"total += this.{s[1]}(sku, qty{arg});")
            elif t == "audit":
                lines.append(f"this.{s[1]}.record(sku.code, qty);")
            elif t == "avail":
                lines.append(f"total += this.{s[1]}.available(sku);")
            elif t == "cfg":
                if not self.m.single:
                    imps.setdefault("src/config/Config.ts", {})["intValue"] = ("intValue", False)
                lines.append('total += Math.floor(intValue("inventory.reserve.max") / 10);')
        body = "".join(f"    {ln}\n" for ln in lines)
        doc = f"  /** {'Books' if m.direct else 'Works out'} the {m.name} of qty units of sku. */\n"
        return f"\n{doc}  {m.name}(sku: {sku}, qty: number{reason}): number {{\n{body}    return total;\n  }}\n"

    # ----------------------------------------------------------------------------- tests

    def test_file(self, tf: TestFile, hidden: bool = False, path: str | None = None) -> str:
        if path is None:
            path = f"test/{'shop' if self.m.single else tf.pkg}.test.ts"
            if tf.tests_target and not self.m.single:
                path = "test/inventory.test.ts"
        imps: dict = {"node:test": {"test": ("test", False)}, "node:assert/strict": {}}
        body = ""
        for case in tf.cases:
            body += f'\ntest("{case.name}", () => {{\n' + "".join(f"  {ln}\n" for ln in self.steps(case.steps, path, imps)) + "});\n"
        head = self.header(path, {k: v for k, v in imps.items() if k != "node:assert/strict"})
        head = 'import assert from "node:assert/strict";\n' + head
        self.files[path] = head + body
        return path

    def steps(self, steps: list, path: str, imps: dict) -> list[str]:
        out = []
        made_sku = False
        T = self.v.target
        for s in steps:
            t = s[0]
            if t == "inv":
                inv = self.use(self.m.inventory, path, imps, False)
                sku = self.use(self.m.sku, path, imps, False)
                out.append(f"const {s[1]} = new {inv}();")
                if not made_sku:
                    out.append(f'const sku = new {sku}("{SKU}");')
                    made_sku = True
                if s[2]:
                    out.append(f"{s[1]}.receive(sku, {s[2]});")
            elif t == "reserve":
                arg = ', "test"' if self.v.sig else ""
                out.append(f"{s[1]}.{T}(sku, {s[2]}{arg});")
            elif t == "reserve_reason":
                out.append(f'{s[1]}.{T}(sku, {s[2]}, "{s[3]}");')
            elif t == "reserve_fails":
                arg = ', "test"' if self.v.sig else ""
                out.append(f"assert.throws(() => {s[1]}.{T}(sku, {s[2]}{arg}), /{s[3]}/);")
            elif t == "reserve_refused":
                out.append(f"assert.throws(() => {s[1]}.{T}(sku, {s[2]}));")
            elif t == "release":
                out.append(f"{s[1]}.release(sku, {s[2]});")
            elif t == "eq_reserved":
                out.append(f"assert.equal({s[1]}.reserved(sku), {s[2]});")
            elif t == "eq_available":
                out.append(f"assert.equal({s[1]}.available(sku), {s[2]});")
            elif t == "eq_last":
                out.append(f"assert.equal({s[1]}.lastReason(), {json.dumps(s[2])});")
            elif t == "unit":
                out.append(f"const {s[1]} = {self.construct(s[2], path, imps)};")
            elif t == "call":
                arg = f', "{s[5]}"' if len(s) > 5 else (', "test"' if self.v.sig and s[2].meth(s[3]).direct else "")
                out.append(f"{s[1]}.{s[3]}(sku, {s[4]}{arg});")
            elif t == "eq_describe":
                out.append(f"assert.equal({s[1]}.describe(), {json.dumps(s[2])});")
            elif t == "la_new":
                out.append(f"const {s[1]} = new {self.use(s[2], path, imps, False)}();")
            elif t == "la_reserve":
                out.append(f'assert.equal({s[1]}.reserve("{s[3]}", {s[4]}), {"true" if s[5] else "false"});')
            elif t == "la_describe":
                out.append(f"assert.match({s[1]}.describe(), /reserved/);")
            elif t == "eq_cfg":
                imps.setdefault("src/config/Config.ts", {})["intValue"] = ("intValue", False)
                out.append(f'assert.equal(intValue("{s[1]}"), {s[2]});')
            elif t == "no_method":
                out.append(f'assert.equal("{s[2]}" in {s[1]}, false, "Inventory still has {s[2]}");')
            elif t == "has_method":
                out.append(f'assert.equal(typeof ({s[1]} as unknown as Record<string, unknown>)["{s[2]}"], "function");')
        return out

    def construct(self, c: Cls, path: str, imps: dict, inv: str = "inv") -> str:
        args = []
        for d in c.deps:
            if d.kind == "inventory":
                args.append(inv)
            elif d.kind in ("lookalike", "audit"):
                args.append(f"new {self.ref(d.cls, path, imps, False, True)}()")
            else:
                args.append(self.construct(d.cls, path, imps, inv))
        return f"new {self.use(c, path, imps, False)}({', '.join(args)})"


TSCONFIG = """{
  "compilerOptions": {
    "target": "es2023",
    "lib": ["es2023"],
    "module": "nodenext",
    "moduleResolution": "nodenext",
    "strict": true,
    "noEmit": true,
    "allowImportingTsExtensions": true,
    "erasableSyntaxOnly": true,
    "verbatimModuleSyntax": true,
    "types": ["node"]
  },
  "include": ["src", "test"]
}
"""

def package_lock() -> str:
    """The shop fixture's lock (TypeScript and Node's types, nothing else), under this project's name."""
    lock = json.loads((Path(__file__).resolve().parents[2] / "fixtures" / "shop" / "web" / "package-lock.json").read_text())
    lock["name"] = lock["packages"][""]["name"] = "shop"
    return json.dumps(lock, indent=2) + "\n"


EMITTERS = {"go": GoEmitter, "java": JavaEmitter, "ts": TsEmitter}


# ------------------------------------------------------------------------------------- the API

_MODELS: dict[int, Model] = {}


def model(rung: int) -> Model:
    if rung not in _MODELS:
        _MODELS[rung] = Model(rung)
    return _MODELS[rung]


def emit(lang: str, rung: int, variant: str = "baseline") -> Emitter:
    e = EMITTERS[lang](model(rung), Variant(variant))
    e.emit()
    return e


def write(files: dict[str, str], out: Path) -> None:
    for rel, text in files.items():
        p = out / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text)


def method_key(lang: str, u: Cls, m: Meth) -> str:
    return f"{u.name}.{cap(m.name) if lang == 'go' else m.name}"


def target_address(lang: str) -> str:
    return "Inventory.Reserve" if lang == "go" else "Inventory.reserve"


def decl_path(lang: str, rung: int, variant: str = "baseline") -> str:
    e = EMITTERS[lang](model(rung), Variant(variant))
    if lang == "go":
        return e.path(model(rung).inventory)
    if lang == "java":
        return e.path(model(rung).inventory)
    return e.mod(model(rung).inventory)


@functools.cache
def use_files(lang: str, rung: int) -> dict[str, int]:
    """Every file that calls Inventory.reserve, with its calls (main sources and tests)."""
    e = emit(lang, rung)
    pat = {"go": r"\.Reserve\(sku,", "java": r"\b(?:inv|store|goods|warehouse|onHand)\.reserve\(sku,|this\.\w+\.reserve\(sku,",
           "ts": r"\b(?:inv|store|goods|warehouse|onHand)\.reserve\(sku,|this\.\w+\.reserve\(sku,"}[lang]
    out = {}
    for rel, text in e.files.items():
        n = len(re.findall(pat, text))
        if n:
            out[rel] = n
    return out


@functools.cache
def truth(lang: str, rung: int) -> dict:
    """The answers and the figures of a rung (what the report plots against)."""
    m = model(rung)
    e = emit(lang, rung)
    src = {p: t for p, t in e.files.items() if p.endswith((".go", ".java", ".ts"))}
    main = {p: t for p, t in src.items() if not is_test(p)}
    tests = {p: t for p, t in src.items() if is_test(p)}
    uses = use_files(lang, rung)
    main_uses = {p: n for p, n in uses.items() if not is_test(p)}
    type_files = sorted(p for p, t in src.items() if refers_to_type(lang, rung, p, t))
    callers = sorted({method_key(lang, u, mm) for u, mm in m.callers()})
    direct = sorted({method_key(lang, u, mm) for u, mm in m.callers() if mm.direct})
    return {
        "lang": lang, "rung": rung,
        "files": len(main), "test_files": len(tests),
        "lines": sum(t.count("\n") for t in main.values()), "test_lines": sum(t.count("\n") for t in tests.values()),
        "uses": sum(uses.values()), "use_files": sorted(uses), "main_uses": sum(main_uses.values()),
        "main_use_files": len(main_uses),
        "callers": callers, "direct_callers": direct,
        "type_files": type_files,
        "touched": {
            "usages": 0,
            "rename": len(uses) + 1,
            "move": len(type_files) + (0 if m.single else 0),
            "signature": len(set(uses) | {decl_path(lang, rung)} | second_files(lang, rung)),
            "editask": 1,
        },
        "lookalike_calls": SPEC[rung]["la_calls"], "lookalike_types": SPEC[rung]["lookalikes"],
        "audit_holders": SPEC[rung]["audit"],
    }


def second_files(lang: str, rung: int) -> set:
    m = model(rung)
    e = EMITTERS[lang](m, Variant("baseline"))
    out = set()
    for u in m.units:
        if any(mm.second for mm in u.methods):
            out.add(e.path(u) if lang != "ts" else e.mod(u))
    return out


def refers_to_type(lang: str, rung: int, path: str, text: str) -> bool:
    if model(rung).single:
        return True
    if lang == "go":
        return "inventory.Inventory" in text or "inventory.New()" in text or path.startswith("inventory/")
    if lang == "java":
        return "com.acme.shop.inventory.Inventory;" in text or "/inventory/" in path
    return "/inventory/Inventory.ts" in text or path == "src/inventory/Inventory.ts" or "./Inventory.ts" in text


def is_test(path: str) -> bool:
    return path.endswith("_test.go") or path.startswith("src/test/") or path.startswith("test/")


# ---------------------------------------------------------------------------- the hidden tests

def hidden(lang: str, rung: int, op: str) -> dict[str, str]:
    """The files a task's check adds to the agent's tree: its hidden test, written against the
    tree after the operation (the variant of the same name)."""
    m = model(rung)
    variant = {"rename": "rename", "move": "move", "signature": "signature", "editask": "editask"}[op]
    e = EMITTERS[lang](m, Variant(variant))
    T = e.v.target
    cases = []
    if op == "rename":
        steps = [("inv", "inv", 100), ("reserve", "inv", 3), ("eq_reserved", "inv", 3),
                 ("no_method", "inv", "reserve" if lang != "go" else "Reserve")]
        cases.append(TestCase("hiddenRenamed", steps))
        for la in m.lookalikes:
            cases.append(TestCase(f"hidden{la.name}KeepsReserve", [("la_new", "b", la), ("la_reserve", "b", la, "H", 1, True)]))
        cases += callers_cases(m, call_reason=None)
    elif op == "move":
        steps = [("inv", "inv", 100), ("reserve", "inv", 3), ("eq_reserved", "inv", 3)]
        if lang == "java" and not m.single:
            steps.append(("class_gone", "com.acme.shop.inventory.Inventory"))
        cases.append(TestCase("hiddenMoved", steps))
        cases += callers_cases(m, call_reason=None)
    elif op == "signature":
        cases.append(TestCase("hiddenReason", [("inv", "inv", 100), ("eq_last", "inv", ""), ("reserve_reason", "inv", 2, "why"),
                                               ("eq_last", "inv", "why"), ("eq_reserved", "inv", 2)]))
        for la in m.lookalikes:
            cases.append(TestCase(f"hidden{la.name}KeepsReserve", [("la_new", "b", la), ("la_reserve", "b", la, "H", 1, True)]))
        cases += callers_cases(m, call_reason="hidden")
    elif op == "editask":
        cases.append(TestCase("hiddenRefusesNonPositive", [("inv", "inv", 100), ("reserve_refused", "inv", 0), ("reserve_refused", "inv", -2),
                                                           ("eq_reserved", "inv", 0), ("reserve", "inv", 1), ("eq_reserved", "inv", 1)]))
    tf = TestFile("ladderhidden" if not m.single else "shop", "Hidden", cases)
    e.files = {}
    if lang == "go":
        if m.single:
            e.test_file(tf, path="ladder_hidden_test.go")
        else:
            e.files["ladderhidden/doc.go"] = "// Package ladderhidden holds a hidden test of the bench.\npackage ladderhidden\n"
            tf.pkg = "ladderhidden"
            e.test_file(tf, path="ladderhidden/hidden_test.go")
    elif lang == "java":
        if m.single:
            e.test_file(tf, path="src/test/java/com/acme/shop/LadderHiddenTest.java", cls_name="LadderHiddenTest")
        else:
            tf.pkg = "ladderhidden"
            e.test_file(tf, path="src/test/java/com/acme/shop/ladderhidden/LadderHiddenTest.java", cls_name="LadderHiddenTest")
    else:
        e.test_file(tf, path="test/ladder-hidden.test.ts")
    return dict(e.files)


def callers_cases(m: Model, call_reason: str | None) -> list[TestCase]:
    """A case per direct and second-level caller: its call reserves what it did before (and,
    with a reason, passes the reason on: a direct caller the one it is given, a second-level one
    "auto")."""
    cases = []
    for u, mm in m.callers():
        steps = [("inv", "inv", 1000), ("unit", "u", u)]
        if call_reason is not None and mm.direct:
            steps.append(("call", "u", u, mm.name, 2, call_reason))
            steps.append(("eq_last", "inv", call_reason))
        else:
            steps.append(("call", "u", u, mm.name, 2))
            if call_reason is not None:
                steps.append(("eq_last", "inv", "auto"))
        steps.append(("eq_reserved", "inv", m.reserves(u, mm)))
        cases.append(TestCase(f"hidden{u.name}{cap(mm.name)}", steps))
    return cases


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("out", type=Path)
    ap.add_argument("--lang", action="append", choices=LANGS)
    ap.add_argument("--rung", action="append", type=int, choices=RUNGS)
    ap.add_argument("--variant", default="baseline", choices=VARIANTS)
    ap.add_argument("--hidden", choices=["rename", "move", "signature", "editask"], help="also write this operation's hidden test")
    ns = ap.parse_args()
    for lang in ns.lang or LANGS:
        for rung in ns.rung or RUNGS:
            d = ns.out / f"{lang}-{rung}"
            e = emit(lang, rung, ns.variant)
            write(e.files, d)
            if ns.hidden:
                write(hidden(lang, rung, ns.hidden), d)
            t = truth(lang, rung)
            print(json.dumps({k: t[k] for k in ("lang", "rung", "files", "lines", "test_files", "uses", "main_uses", "main_use_files", "touched")}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

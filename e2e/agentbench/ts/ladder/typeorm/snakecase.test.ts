import assert from "node:assert/strict"
import { test } from "node:test"
import { snakeCase } from "./StringUtils.ts"

test("snakeCase turns spaces and hyphens into underscores", () => {
    assert.equal(snakeCase("Order Item"), "order_item")
    assert.equal(snakeCase("order-item"), "order_item")
    assert.equal(snakeCase("order  item"), "order_item")
})

test("snakeCase keeps what it did", () => {
    assert.equal(snakeCase("OrderItem"), "order_item")
    assert.equal(snakeCase("HTTPServer"), "http_server")
    assert.equal(snakeCase("order_item"), "order_item")
    assert.equal(snakeCase("item2Price"), "item2_price")
})

package com.example

fun main(args: Array<String>) {
    println(Report.describe(args.firstOrNull()?.toDouble() ?: 1.0))
}

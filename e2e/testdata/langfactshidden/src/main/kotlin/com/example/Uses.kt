package com.example

fun use(grid: Grid): Int {
    twice { println(grid.name) }
    println(kindOf<Grid>())
    println(pad("a"))
    println("b".shout())
    println(pay(Money(5)))
    println(spelledInKotlin())
    println(Grid())
    return grid[LIMIT]
}

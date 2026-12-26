package com.example

interface Tagged {
    fun tag(): String = "t"
    val level: Int get() = 1
}

open class Entity<K> {
    var id: Int? = null
    val isNew: Boolean
        get() = id == null

    open fun touch() {}

    fun reset(n: Int = 0): Int = n

    open fun keep(k: K) {}

    fun unused() {}
}

open class Named : Entity<String>(), Tagged {
    var name: String? = null

    override fun touch() {}

    override fun keep(k: String) {}
}

class Pet : Named()

class Loud(t: Tagged) : Tagged by t

class Tally : Counter()

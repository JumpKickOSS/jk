package com.example

import com.example.Limits.FLOOR

class Copies : Limits() {
    fun most(): Int = Limits.CEILING

    fun least(): Int = FLOOR

    fun inherited(): String = "at most $CEILING"
}

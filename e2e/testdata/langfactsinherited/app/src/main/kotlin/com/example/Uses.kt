package com.example

fun uses(p: Pet, l: Loud, t: Tally): String? {
    if (p.isNew) p.touch()
    p.id = 3
    p.reset()
    p.keep("k")
    p.tag()
    l.tag()
    t.bump()
    t.count = p.level
    return p.name
}

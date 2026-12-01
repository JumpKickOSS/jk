package com.example

import static com.example.Checks.check
import static com.example.Checks.only

class UsesChecks {
    void strings() {
        def actual = '''
.*foo.*
'''
        check(actual)
        check(/.*bar.*/)
        only(actual)
    }

    def again(v) {
        check(v)
    }
}

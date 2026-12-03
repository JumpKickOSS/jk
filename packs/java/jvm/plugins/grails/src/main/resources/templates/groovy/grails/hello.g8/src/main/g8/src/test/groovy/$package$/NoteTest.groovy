package $package$

import static org.junit.jupiter.api.Assertions.assertEquals

import org.junit.jupiter.api.Test

class NoteTest {

    @Test
    void a_note_keeps_its_title_and_body() {
        def note = new Note(title: 'hello', body: 'from jk')
        assertEquals('hello', note.title)
        assertEquals('from jk', note.body)
    }
}

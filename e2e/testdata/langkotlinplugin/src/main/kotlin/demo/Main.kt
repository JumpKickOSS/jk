package demo

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json

@Serializable data class Greeting(val message: String)

// Greeting.serializer() exists only when the serialization compiler plugin ran.
fun main() {
    println(Json.encodeToString(Greeting.serializer(), Greeting("hello")))
}

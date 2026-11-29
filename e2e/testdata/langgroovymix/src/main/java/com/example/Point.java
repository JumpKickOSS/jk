package com.example;

/** Lombok writes the getters: Groovy's joint sweep must run the processor to see them. */
@lombok.Value
public class Point {
    int x;
    int y;
}

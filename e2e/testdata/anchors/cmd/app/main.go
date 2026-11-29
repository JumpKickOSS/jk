// Command app serves on APP_PORT.
package main

import (
	"fmt"
	"os"
)

func main() { fmt.Println(os.Getenv("APP_PORT")) }

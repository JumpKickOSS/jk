// Command shop serves the shop on the database its deployment names.
package main

import (
	"fmt"
	"os"
)

func main() { fmt.Println(os.Getenv("SHOP_DB_URL")) }

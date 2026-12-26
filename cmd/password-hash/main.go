package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/hatinati2/IranStock-Watcher-go/internal/auth"
)

func main() {
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 4097))
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not read password from standard input")
		os.Exit(1)
	}
	if len(raw) > 4096 {
		fmt.Fprintln(os.Stderr, "password is too long")
		os.Exit(1)
	}
	password := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	encoded, err := auth.HashPassword(password)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(encoded)
}

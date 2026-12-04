// Command lansync syncs folders between a LAN server and its clients.
package main

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
)

const usage = `usage:
  lansync keygen
  lansync server -c <config> [-init]
  lansync client -c <config> [-once] [-check]
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = keygen()
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "lansync:", err)
		os.Exit(1)
	}
}

func keygen() error {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return err
	}
	fmt.Println(base64.StdEncoding.EncodeToString(k))
	return nil
}

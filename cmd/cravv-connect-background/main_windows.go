package main

import "os"

func main() {
	self, err := os.Executable()
	if err == nil {
		err = launch(self, os.Args[1:])
	}
	if err != nil {
		os.Exit(1)
	}
}

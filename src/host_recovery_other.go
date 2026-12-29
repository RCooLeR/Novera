//go:build !windows

package main

import "log"

func showHostFailure(message string) {
	log.Print(message)
}

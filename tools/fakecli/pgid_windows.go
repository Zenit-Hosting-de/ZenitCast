//go:build !unix

package main

func pgid() int { return 0 }

//go:build !unix

package main

func lockDir(string) (func(), error) { return func() {}, nil }

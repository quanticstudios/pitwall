//go:build race

package codemode_test

// TSan shadow memory meets the OS limit before the Go stack meets its cap.
const race = true

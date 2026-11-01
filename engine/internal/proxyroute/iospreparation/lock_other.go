//go:build !darwin && !linux

package iospreparation

func lockFile(string) (func(), error) { return nil, ErrInvalid }

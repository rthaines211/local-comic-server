//go:build !darwin

package main

import "os"

func parentEnd() { lookForParent(os.Getppid()) }

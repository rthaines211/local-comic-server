//go:build !linux

package main

import "github.com/rthaines211/gutter-server/config"

// runAsChosen is for the Docker image only.
func runAsChosen(*config.Config) error { return nil }

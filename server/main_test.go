package server

func init() { seenGo = func(f func()) { f() } }

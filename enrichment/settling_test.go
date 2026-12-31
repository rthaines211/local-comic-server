package enrichment_test

import "github.com/rthaines211/gutter-server/server"

func init() { server.SetSettling(0, 0) } // the tests make their comics just before a scan

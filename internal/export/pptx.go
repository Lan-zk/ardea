package export

import (
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/workspace"
)

// ExportPPTX shares the standalone writer with Service. Importing export from
// service would pull pipeline back into its own in-package integration tests.
func ExportPPTX(doc workspace.OutputDoc, outPath string) error {
	return service.ExportPPTX(doc, outPath)
}

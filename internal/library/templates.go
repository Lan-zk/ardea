package library

import "embed"

//go:embed templates/* templates/schema/* templates/schema/page-types/* templates/schema/prompts/* templates/curation/* templates/wiki/*
var defaultTemplates embed.FS

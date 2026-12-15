package main

import (
	"flag"
	"log"

	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/ui"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func main() {
	var dir string
	flag.StringVar(&dir, "library", ".", "library directory")
	flag.StringVar(&dir, "L", ".", "library directory")
	flag.Parse()
	if err := run(dir); err != nil {
		log.Fatal(err)
	}
}

func run(dir string) error {
	s, err := service.Open(dir)
	if err != nil {
		return err
	}
	defer s.Close()
	e := pipeline.NewEngine(s.Lib, s.Meta, s.Lexical, s.Vector, s.Provider, s.Budget)
	a := ui.NewApp(s, e)
	defer a.Close()
	return app.RunCanvas(a.Config(), &gfx.Canvas{})
}

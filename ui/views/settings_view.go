package views

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/pelletier/go-toml/v2"
	v "github.com/vivaui/viva/ui"
)

type Settings struct{ values [6]string }

func (f *Settings) Load(cfg model.LibraryConfig) {
	f.values = [6]string{cfg.LLM.BaseURL, cfg.LLM.FastModel, cfg.LLM.StrongModel, cfg.Embedding.Model, cfg.Build.DefaultMode, strconv.FormatFloat(cfg.Build.DefaultBudget, 'f', -1, 64)}
}

func (f *Settings) Draw(c v.C, s *service.Service, disabled bool, start func(string)) (msg string) {
	v.Scroll(c).Fill().Pad(20).Gap(14).Children(func() {
		heading(c, "Provider & build defaults")
		for i, label := range [...]string{"llm.base_url", "llm.fast_model", "llm.strong_model", "embedding.model", "build.default_mode", "build.default_budget_usd"} {
			v.Row(c.Key(label)).FillWidth().Items(v.Center).Gap(14).Children(func() {
				v.Text(c, label).Width(210)
				v.TextField(c, &f.values[i], label, "").Grow(1).MaxWidth(560)
			})
		}
		if v.Button(c, "Save Settings").Disabled(disabled).Clicked() {
			if err := f.save(s); err != nil {
				msg = err.Error()
			} else {
				msg = "Saved · restart to apply provider changes"
			}
		}
		heading(c, "Library maintenance")
		v.Text(c, "Preview writes pages and can incur model charges.").Muted()
		v.Row(c).Gap(12).Children(func() {
			for _, label := range [...]string{"Run Lint", "Run Build (Preview)"} {
				if v.Button(c, label).Outline().Disabled(disabled).Clicked() {
					start(label)
				}
			}
		})
	})
	return
}

func (f *Settings) save(s *service.Service) error {
	a := f.values
	budget, err := strconv.ParseFloat(a[5], 64)
	if err != nil || budget < 0 || math.IsNaN(budget) || math.IsInf(budget, 0) {
		return errors.New("enter a finite, nonnegative budget")
	}
	if a[4] != "preview" && a[4] != "full" {
		return errors.New("mode must be preview or full")
	}
	path := filepath.Join(s.Lib.Root, "ardea.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// The live config can contain secrets resolved from environment variables.
	var cfg model.LibraryConfig
	if err = toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&cfg); err != nil {
		return err
	}
	cfg.LLM.BaseURL, cfg.LLM.FastModel, cfg.LLM.StrongModel = a[0], a[1], a[2]
	cfg.Embedding.Model = a[3]
	cfg.Build.DefaultMode, cfg.Build.DefaultBudget = a[4], budget
	data, err = toml.Marshal(cfg)
	if err != nil {
		return err
	}
	if err = replace(path, data); err != nil {
		return err
	}
	s.Lib.Config.Build = cfg.Build
	return nil
}

func replace(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".ardea-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

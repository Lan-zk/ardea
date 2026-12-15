package views

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Lan-zk/ardea/internal/configimport"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/pelletier/go-toml/v2"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

type Settings struct {
	baseURL       string
	apiKey        string
	hasSavedKey   bool
	savedKeyHint  string
	fastModel     string
	strongModel   string
	embedLocal    bool
	embedBaseURL  string
	embedModel    string
	buildMode     string
	budgetText    string
	magpieDir     string
	magpie        *configimport.MagpieSnapshot
	magpieErr     string
	selectedSrcID string
}

func (f *Settings) Load(cfg model.LibraryConfig) {
	f.baseURL = cfg.LLM.BaseURL
	f.apiKey = ""
	f.hasSavedKey = cfg.LLM.APIKey != ""
	f.savedKeyHint = configimport.RedactKey(cfg.LLM.APIKey)
	f.fastModel = cfg.LLM.FastModel
	f.strongModel = cfg.LLM.StrongModel
	embProv := strings.ToLower(strings.TrimSpace(cfg.Embedding.Provider))
	f.embedLocal = embProv == "local" || embProv == "none"
	f.embedBaseURL = cfg.Embedding.BaseURL
	f.embedModel = cfg.Embedding.Model
	if cfg.Build.DefaultMode == "full" {
		f.buildMode = "full"
	} else {
		f.buildMode = "preview"
	}
	f.budgetText = strconv.FormatFloat(cfg.Build.DefaultBudget, 'f', -1, 64)
}

// DetectMagpie scans ~/.config/magpie (or custom dir) for usable gateway & provider endpoints.
func (f *Settings) DetectMagpie() {
	snap, err := configimport.DiscoverMagpie(f.magpieDir)
	if err != nil {
		f.magpie = nil
		f.magpieErr = err.Error()
		return
	}
	f.magpie = snap
	f.magpieErr = ""
	if f.selectedSrcID == "" && len(snap.Sources) > 0 {
		if src, err := snap.FindSource(""); err == nil {
			f.selectedSrcID = src.ID
		}
	}
}

func (f *Settings) Draw(c v.C, s *service.Service, disabled bool, start func(string)) (reloaded bool, msg string) {
	v.Row(c).Fill().MinHeight(0).Gap(16).Children(func() {
		// Left column: Magpie one-click import + Library maintenance
		panel(c).Width(470).Children(func() {
			heading(c, "Magpie Quick Import (~/.config/magpie)")
			v.Row(c).FillWidth().Gap(10).Items(v.Center).Children(func() {
				if v.Button(c, "Detect Magpie").Outline().Disabled(disabled).Clicked() {
					f.DetectMagpie()
					if f.magpie != nil {
						msg = fmt.Sprintf("Detected %d Magpie source(s)", len(f.magpie.Sources))
					} else {
						msg = f.magpieErr
					}
				}
				if f.magpie != nil && len(f.magpie.Sources) > 0 {
					v.Text(c, fmt.Sprintf("%d source(s) found", len(f.magpie.Sources))).Muted()
				} else if f.magpieErr != "" {
					v.Text(c, "Magpie not detected").Muted()
				}
			})

			if f.magpie != nil && len(f.magpie.Sources) > 0 {
				v.Row(c).FillWidth().Gap(6).Children(func() {
					maxShow := len(f.magpie.Sources)
					if maxShow > 4 {
						maxShow = 4
					}
					for i := 0; i < maxShow; i++ {
						src := f.magpie.Sources[i]
						label := src.ID
						if src.ID == "gateway" {
							label = "Gateway"
						}
						b := v.Button(c.Key("src-"+src.ID), truncateLabel(label, 12))
						if f.selectedSrcID != src.ID {
							b.Ghost()
						}
						if b.Clicked() {
							f.selectedSrcID = src.ID
						}
					}
				})

				if src, err := f.magpie.FindSource(f.selectedSrcID); err == nil {
					v.Column(c).FillWidth().Pad(10).Gap(8).Radius(10).Background(gfx.RGB24(0xffffff)).Children(func() {
						status := "configured"
						if src.Kind == "gateway" {
							if src.Available {
								status = "online"
							} else {
								status = "offline"
							}
						}
						v.Text(c, fmt.Sprintf("%s · %s", src.Name, status)).Bold().Ellipsis()
						v.Text(c, src.BaseURL).Muted().Ellipsis()

						if len(src.Models) > 0 {
							v.Text(c, "Fast model:").Muted()
							v.Row(c).FillWidth().Gap(6).Children(func() {
								limit := len(src.Models)
								if limit > 3 {
									limit = 3
								}
								for i := 0; i < limit; i++ {
									m := src.Models[i]
									b := v.Button(c.Key("fast-"+m), truncateLabel(m, 14))
									if f.fastModel != m {
										b.Outline()
									}
									if b.Clicked() {
										f.fastModel = m
									}
								}
							})
							v.Text(c, "Strong model:").Muted()
							v.Row(c).FillWidth().Gap(6).Children(func() {
								limit := len(src.Models)
								if limit > 3 {
									limit = 3
								}
								for i := 0; i < limit; i++ {
									m := src.Models[i]
									b := v.Button(c.Key("strong-"+m), truncateLabel(m, 14))
									if f.strongModel != m {
										b.Outline()
									}
									if b.Clicked() {
										f.strongModel = m
									}
								}
							})
						}

						if v.Button(c, "Import & Apply").Disabled(disabled).Clicked() {
							if err := f.importMagpieSource(s, src); err != nil {
								msg = err.Error()
							} else {
								reloaded = true
								msg = "Imported " + src.ID + " · ready to test"
							}
						}
					})
				}
			}

			heading(c, "Library Maintenance")
			v.Text(c, "Preview builds sample chapters; local embeddings need no key.").Muted()
			v.Row(c).Gap(10).Children(func() {
				for _, label := range [...]string{"Run Lint", "Run Build (Preview)"} {
					if v.Button(c, label).Outline().Disabled(disabled).Clicked() {
						start(label)
					}
				}
			})
		})

		// Right column: Editable Provider & Model Settings
		v.Scroll(c).FillHeight().Grow(1).MinHeight(0).Pad(16).Gap(12).Children(func() {
			heading(c, "Provider & Model Settings")
			drawField(c, "llm.base_url", &f.baseURL, "http://127.0.0.1:3425/v1")
			keyPlaceholder := "sk-... (enter to set or replace)"
			if f.hasSavedKey {
				keyPlaceholder = "saved (" + f.savedKeyHint + ") — leave blank to keep"
			}
			drawField(c, "llm.api_key", &f.apiKey, keyPlaceholder)
			drawField(c, "llm.fast_model", &f.fastModel, "auto/deepseek-flash")
			drawField(c, "llm.strong_model", &f.strongModel, "auto/deepseek-v4-pro")

			v.Row(c).FillWidth().Items(v.Center).Gap(14).Children(func() {
				v.Text(c, "embedding.provider").Width(190)
				bLocal := v.Button(c, "Local (No API Key)")
				if !f.embedLocal {
					bLocal.Outline()
				}
				if bLocal.Clicked() {
					f.embedLocal = true
				}
				bRemote := v.Button(c, "OpenAI-Compatible")
				if f.embedLocal {
					bRemote.Outline()
				}
				if bRemote.Clicked() {
					f.embedLocal = false
				}
			})
			if !f.embedLocal {
				drawField(c, "embedding.base_url", &f.embedBaseURL, "https://api.openai.com/v1")
				drawField(c, "embedding.model", &f.embedModel, "text-embedding-3-small")
			}

			v.Row(c).FillWidth().Items(v.Center).Gap(14).Children(func() {
				v.Text(c, "build.default_mode").Width(190)
				for _, m := range [...]string{"preview", "full"} {
					b := v.Button(c.Key("mode-"+m), m)
					if f.buildMode != m {
						b.Outline()
					}
					if b.Clicked() {
						f.buildMode = m
					}
				}
			})
			drawField(c, "build.default_budget_usd", &f.budgetText, "5.0")

			v.Row(c).Gap(10).Children(func() {
				if v.Button(c, "Save & Apply").Disabled(disabled).Clicked() {
					if err := f.save(s); err != nil {
						msg = err.Error()
					} else {
						reloaded = true
						msg = "Saved & applied live provider"
					}
				}
				if v.Button(c, "Test Connection").Outline().Disabled(disabled).Clicked() {
					start("Test Connection")
				}
			})
		})
	})
	return reloaded, msg
}

func drawField(c v.C, label string, val *string, placeholder string) {
	v.Row(c.Key(label)).FillWidth().Items(v.Center).Gap(12).Children(func() {
		v.Text(c, label).Width(190)
		v.TextField(c, val, label, placeholder).Grow(1).MaxWidth(480)
	})
}

func (f *Settings) importMagpieSource(s *service.Service, src configimport.MagpieSource) error {
	cfg := s.Lib.Config
	fast := f.fastModel
	strong := f.strongModel
	if fast == "" || fast == "gpt-4o-mini" {
		fast = src.DefaultFast
	}
	if strong == "" || strong == "gpt-4o" {
		strong = src.DefaultStrong
	}
	configimport.ApplyMagpieSource(&cfg, src, fast, strong)
	if err := configimport.SaveConfigAtomic(s.Lib.Root, cfg); err != nil {
		return err
	}
	if err := s.ReloadConfig(); err != nil {
		return err
	}
	f.Load(s.Lib.Config)
	return nil
}

func (f *Settings) save(s *service.Service) error {
	budget, err := strconv.ParseFloat(strings.TrimSpace(f.budgetText), 64)
	if err != nil || budget < 0 || math.IsNaN(budget) || math.IsInf(budget, 0) {
		return errors.New("enter a finite, nonnegative budget")
	}
	if f.buildMode != "preview" && f.buildMode != "full" {
		return errors.New("mode must be preview or full")
	}
	var cfg model.LibraryConfig
	if raw, readErr := os.ReadFile(filepath.Join(s.Lib.Root, "ardea.toml")); readErr == nil {
		_ = toml.Unmarshal(raw, &cfg)
	} else {
		cfg = s.Lib.Config
	}
	cfg.LLM.BaseURL = strings.TrimSpace(f.baseURL)
	if strings.TrimSpace(f.apiKey) != "" {
		cfg.LLM.APIKey = strings.TrimSpace(f.apiKey)
		cfg.LLM.APIKeyEnv = ""
	}
	cfg.LLM.FastModel = strings.TrimSpace(f.fastModel)
	cfg.LLM.StrongModel = strings.TrimSpace(f.strongModel)
	if f.embedLocal {
		cfg.Embedding.Provider = "local"
		cfg.Embedding.Model = "ardea-local-hash-v1"
		cfg.Embedding.Dimension = 256
	} else {
		cfg.Embedding.Provider = "openai-compatible"
		cfg.Embedding.BaseURL = strings.TrimSpace(f.embedBaseURL)
		cfg.Embedding.Model = strings.TrimSpace(f.embedModel)
	}
	cfg.Build.DefaultMode = f.buildMode
	cfg.Build.DefaultBudget = budget

	if err := configimport.SaveConfigAtomic(s.Lib.Root, cfg); err != nil {
		return err
	}
	if err := s.ReloadConfig(); err != nil {
		return err
	}
	f.Load(s.Lib.Config)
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

package service

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/plugins"
)

type parserSelection struct {
	ID, Purpose, Scope string
	Explicit           bool
}

func selectParser(opts AddOptions, c model.BookClassification, p model.ParsersConfig, ext, bookID string) parserSelection {
	ext = normalizeExtension(ext)
	for _, sel := range []parserSelection{
		{opts.Parser, "book_hint", bookID, !opts.FromAPI},
		{c.ParserHint, "book_hint", bookID, false},
		{p.ByProfile[c.Profile], "by_profile", c.Profile, false},
		{p.ByExt[ext], "by_extension", ext, false},
		{p.ByExt[strings.TrimPrefix(ext, ".")], "by_extension", ext, false},
	} {
		sel.ID = strings.TrimSpace(sel.ID)
		if sel.ID != "" && !strings.EqualFold(sel.ID, "auto") {
			return sel
		}
	}
	return parserSelection{ID: "auto", Purpose: "by_extension", Scope: ext}
}

func (s *Service) authorizeParser(cfg library.MachinePluginsConfig, id string, sel parserSelection) (library.MachineParserEntry, error) {
	entry, ok := cfg.Parsers[id]
	if !ok {
		return entry, fmt.Errorf("parser %q not registered", id)
	}
	if !entry.IsEnabled() {
		return entry, fmt.Errorf("parser %q disabled", id)
	}
	if entry.ConfigStatus == "invalid" || entry.ConfigStatus == "incomplete" {
		return entry, fmt.Errorf("parser %q configuration is %s", id, entry.ConfigStatus)
	}
	if !sel.Explicit && !library.HasValidAutoGrantScoped(cfg, s.Lib.Root, id, sel.Purpose, sel.Scope) {
		return entry, fmt.Errorf("parser %q not authorized for %s in this library", id, sel.Purpose)
	}
	return entry, nil
}

func (c parserConfig) manager() (*plugins.Manager, error) {
	if def, err := library.DefaultPluginsConfigPath(); c.path == "" || (err == nil && filepath.Clean(c.path) == filepath.Clean(def)) {
		return plugins.NewDefaultManager()
	}
	dir := filepath.Dir(c.path)
	store, err := filepath.Abs(filepath.Join(dir, "plugins-store"))
	if err != nil {
		return nil, err
	}
	return &plugins.Manager{ConfigPath: c.path, StoreDir: store, LockPath: filepath.Join(dir, "plugins.lock")}, nil
}

func (s *Service) PluginManager() *plugins.Manager {
	mgr, _ := s.parserConfig.manager()
	return mgr
}

func (s *Service) InspectPluginPackage(ctx context.Context, path string) (*plugins.InstallPreview, error) {
	mgr, err := s.parserConfig.manager()
	if err != nil {
		return nil, err
	}
	return mgr.Inspect(ctx, path)
}

func (s *Service) InstallPluginPackage(ctx context.Context, path string, opts plugins.InstallOptions) (*plugins.InstallResult, error) {
	mgr, err := s.parserConfig.manager()
	if err != nil {
		return nil, err
	}
	result, err := mgr.Install(ctx, path, opts)
	if err != nil {
		return nil, err
	}
	return result, s.reloadPlugins(ctx)
}

func (s *Service) UninstallPlugin(ctx context.Context, id string, purgeData bool) error {
	mgr, err := s.parserConfig.manager()
	if err != nil {
		return err
	}
	if err := mgr.Uninstall(ctx, id, purgeData); err != nil {
		return err
	}
	return s.reloadPlugins(ctx)
}

func (s *Service) CleanupPluginTrash(ctx context.Context) error {
	mgr, err := s.parserConfig.manager()
	if err != nil {
		return err
	}
	return mgr.CleanupTrash(ctx)
}

func (c parserConfig) runtimePlugin(id string, entry library.MachineParserEntry) (*parser.FileBatchPlugin, error) {
	mgr, err := c.manager()
	if err != nil {
		return nil, err
	}
	p := parser.NewFileBatchPlugin(id, entry)
	p.DataDir = filepath.Join(mgr.StoreDir, "data", id)
	if entry.Source == "managed" {
		p.Command = filepath.Join(mgr.StoreDir, "installs", entry.Instance, entry.Entry)
	}
	// Registry entries describe capabilities. Execution requires the caller's library and scope.
	p.BeforeExec = func(context.Context) (func(), error) {
		if cfg, err := c.machine(); err != nil || !reflect.DeepEqual(cfg.Parsers[id], entry) {
			return nil, fmt.Errorf("parser %q changed before execution", id)
		}
		return nil, fmt.Errorf("parser %q requires service authorization", id)
	}
	return p, nil
}

func (s *Service) authorizedPlugin(ctx context.Context, id string, sel parserSelection) (*parser.FileBatchPlugin, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg, err := s.parserConfig.machine()
	if err != nil {
		return nil, err
	}
	entry, err := s.authorizeParser(cfg, id, sel)
	if err != nil {
		return nil, err
	}
	p, err := s.parserConfig.runtimePlugin(id, entry)
	if err != nil {
		return nil, err
	}
	mgr, err := s.parserConfig.manager()
	if err != nil {
		return nil, err
	}
	// Selection can happen long before Parse. Authorize the exact snapshot under M.
	p.BeforeExec = nil
	p.BeginExec = func(ctx context.Context, run *parser.FileBatchPlugin) (func(), error) {
		session, err := mgr.BeginExecution(ctx, id, func(current library.MachineParserEntry, settings *plugins.EvaluatedSettings) error {
			if _, err := s.authorizeParser(*settings.Registry, id, sel); err != nil {
				return err
			}
			if !reflect.DeepEqual(current, entry) {
				return fmt.Errorf("parser %q changed before execution", id)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		run.Command = session.Command
		run.DataDir = session.DataDir
		run.RuntimeSettingsJSON = session.RuntimeSettingsJSON
		run.SecretValues = session.SecretValues
		run.HasSecrets = session.HasSecrets
		run.MarkStarted = session.MarkStarted
		return func() { _ = session.Close() }, nil
	}
	return p, nil
}

func (s *Service) resolveParser(ctx context.Context, reg *parser.Registry, ext string, sel parserSelection) (parser.Parser, string, error) {
	if sel.Purpose == "by_extension" {
		sel.Scope = normalizeExtension(ext)
	}
	p, err := reg.Resolve(ext, sel.ID)
	if plugin, ok := p.(*parser.FileBatchPlugin); ok {
		var current *parser.FileBatchPlugin
		current, err = s.authorizedPlugin(ctx, plugin.Name(), sel)
		if err == nil && !current.Supports(ext) {
			err = fmt.Errorf("parser %q no longer supports %q", plugin.Name(), ext)
		}
		p = current
	}
	if err == nil {
		return p, "", nil
	}
	if sel.Explicit || ctx.Err() != nil {
		return nil, "", err
	}
	builtin, fallbackErr := parser.NewDefaultRegistry().Resolve(ext, "auto")
	if fallbackErr != nil {
		return nil, "", fmt.Errorf("%w (no built-in parser for %q, check plugin registration and library authorization)", err, ext)
	}
	return builtin, fmt.Sprintf("%v. Using built-in parser %s.", err, builtin.Name()), nil
}

func (s *Service) maybeOCR(ctx context.Context, reg *parser.Registry, p model.ParsersConfig, o parser.ParseOptions, d *model.CanonicalDocument) (*model.CanonicalDocument, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	id := strings.TrimSpace(p.OCRParser)
	if !strings.EqualFold(o.ParserHint, "pdfium") || d.Quality == nil || d.Quality.PageCount == 0 ||
		!slices.Contains(d.QualityFlags, "low_text") || p.OCRFallback == "off" || strings.EqualFold(id, o.ParserHint) {
		return d, nil
	}
	warn := func(msg string) (*model.CanonicalDocument, error) {
		d.Warnings = append(d.Warnings, msg)
		return d, nil
	}
	if id == "" {
		return warn("Low text coverage. Configure parsers.ocr_parser and retry with --parser <id>.")
	}
	hint := fmt.Sprintf("Low text coverage. Retry with --parser %s --reparse.", id)
	if p.OCRFallback != "auto" {
		return warn(hint)
	}
	target, err := reg.Resolve(filepath.Ext(o.SourcePath), id)
	if err != nil {
		return warn("OCR unavailable: " + err.Error())
	}
	_, ok := target.(*parser.FileBatchPlugin)
	if !ok {
		return warn("OCR target must be an external parser. " + hint)
	}
	target, err = s.authorizedPlugin(ctx, target.Name(), parserSelection{ID: id, Purpose: "ocr_fallback", Scope: ".pdf"})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || !target.Supports(filepath.Ext(o.SourcePath)) {
		return warn("Automatic OCR not authorized. " + hint)
	}
	o.ParserHint = target.Name()
	o.RevisionID = library.NewRevisionID(o.ParserHint)
	candidate, err := target.Parse(ctx, o)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return warn(fmt.Sprintf("OCR %s failed: %v", id, err))
	}
	if ok, reason := parser.ShouldAdoptUpgrade(d, candidate); !ok {
		return warn(fmt.Sprintf("OCR %s rejected: %s", id, reason))
	}
	state, err := loadRevisions(s.Lib)
	if err != nil {
		return nil, err
	}
	if rec := state.Books[o.BookID]; rec.ActiveRev != "" && !rec.Deleted {
		anchors, anns, err := s.loadBookAssets(ctx, o.BookID)
		if err != nil {
			return warn(fmt.Sprintf("%s: unable to verify existing anchors and annotations: %v", ocrAssetRiskWarningPrefix, err))
		}
		sum := simulateAssetMigration(anchors, anns, candidate)
		if sum.risky() {
			return warn(fmt.Sprintf("%s: would leave %d needs_review anchors, %d orphaned anchors, %d unmapped section annotations. Active revision was kept; preview and explicitly confirm this OCR upgrade before replacing it.",
				ocrAssetRiskWarningPrefix, sum.NeedsReview, sum.Orphaned, sum.UnmappedSectionAnnotations))
		}
	}
	return candidate, nil
}

type PluginStatus struct {
	ID             string `json:"id"`
	Enabled        bool   `json:"enabled"`
	LibraryGranted bool   `json:"library_granted"`
	library.MachineParserEntry
	OCRFallback string   `json:"ocr_fallback"`
	OCRTarget   bool     `json:"ocr_target"`
	ByProfile   []string `json:"by_profile,omitempty"`
	ByExt       []string `json:"by_ext,omitempty"`
}
type PluginDoctorCheck struct {
	Name       string `json:"name"`
	Extension  string `json:"extension,omitempty"`
	Capability string `json:"capability,omitempty"`
	Status     string `json:"status"`
	Detail     string `json:"detail,omitempty"`
}

type PluginDoctorReport struct {
	PluginStatus
	Executable     string              `json:"executable,omitempty"`
	OK             bool                `json:"ok"`
	Ran            bool                `json:"ran"`
	DigitalOK      bool                `json:"digital_ok"`
	ScanOK         bool                `json:"scan_ok"`
	ApplicableRan  int                 `json:"applicable_ran"`
	InstanceDigest string              `json:"instance_digest,omitempty"`
	Checks         []PluginDoctorCheck `json:"checks,omitempty"`
	Errors         []string            `json:"errors,omitempty"`
}

func (s *Service) ListPlugins() ([]PluginStatus, error) {
	cfg, err := s.parserConfig.machine()
	if err != nil {
		return nil, err
	}
	p := s.Lib.Config.Parsers
	if p.OCRFallback == "" {
		p.OCRFallback = "prompt"
	}
	out := []PluginStatus{}
	for _, id := range slices.Sorted(maps.Keys(cfg.Parsers)) {
		status := PluginStatus{ID: id, MachineParserEntry: cfg.Parsers[id], OCRFallback: p.OCRFallback, OCRTarget: id == p.OCRParser}
		if status.HasSettings {
			view, err := s.GetPluginSettings(context.Background(), id)
			if err != nil || view.ConfigRev != status.ConfigRev || view.Digest != status.Digest || view.ConfigTrustDigest != status.ConfigTrustDigest {
				status.ConfigStatus = "invalid"
			} else {
				status.ConfigStatus = view.ConfigStatus
				status.EffectiveProcessing = view.EffectiveProcessing
			}
			cfg.Parsers[id] = status.MachineParserEntry
		}
		status.Enabled = status.IsEnabled()
		if status.Source == "" {
			status.Source = "manual"
		}
		if status.Processing == "" {
			status.Processing = "local"
		}
		if status.EffectiveProcessing == "" {
			status.EffectiveProcessing = status.Processing
		}
		for _, grant := range cfg.AutoGrants {
			if grant.PluginID == id && library.HasValidAutoGrantScoped(cfg, s.Lib.Root, id, grant.Purpose, grant.Scope) {
				status.LibraryGranted = true
				break
			}
		}
		for _, key := range slices.Sorted(maps.Keys(p.ByProfile)) {
			if p.ByProfile[key] == id {
				status.ByProfile = append(status.ByProfile, key)
			}
		}
		for _, key := range slices.Sorted(maps.Keys(p.ByExt)) {
			if p.ByExt[key] == id {
				status.ByExt = append(status.ByExt, key)
			}
		}
		out = append(out, status)
	}
	return out, nil
}

func (r *PluginDoctorReport) addCheck(name, ext, capability, status, detail string) {
	r.Checks = append(r.Checks, PluginDoctorCheck{Name: name, Extension: ext, Capability: capability, Status: status, Detail: detail})
	if status == "fail" {
		r.Errors = append(r.Errors, detail)
	}
}

func (r *PluginDoctorReport) addFail(name, ext, capability string, err error) {
	r.addCheck(name, ext, capability, "fail", err.Error())
}

func (r *PluginDoctorReport) appendStaticChecks() {
	for _, ext := range normalizedExtensions(r.Extensions) {
		r.addCheck("ext:"+ext, ext, "", "untested", "static check only; run with --run")
	}
	for _, capability := range normalizedCapabilities(r.Capabilities) {
		r.addCheck("cap:"+capability, "", capability, "untested", "static check only; run with --run")
	}
}

func normalizeExtension(ext string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext == "" {
		return ""
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return ext
}

func normalizedExtensions(exts []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range exts {
		ext := normalizeExtension(raw)
		if ext == "" || seen[ext] {
			continue
		}
		seen[ext] = true
		out = append(out, ext)
	}
	return out
}

func normalizedCapabilities(caps []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range caps {
		capability := strings.ToLower(strings.TrimSpace(raw))
		if capability == "" || seen[capability] {
			continue
		}
		seen[capability] = true
		out = append(out, capability)
	}
	return out
}

func doctorExecutable(plugin *parser.FileBatchPlugin) (string, error) {
	if plugin.Source == "managed" {
		info, err := os.Lstat(plugin.Command)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("parser %s entry is not a regular file", plugin.Name())
		}
		if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
			return "", fmt.Errorf("parser %s entry is not executable", plugin.Name())
		}
		return plugin.Command, nil
	}
	return exec.LookPath(plugin.Command)
}

func (s *Service) DoctorPlugins(ctx context.Context, id string, runCheck bool) ([]PluginDoctorReport, error) {
	statuses, err := s.ListPlugins()
	if err != nil {
		return nil, err
	}
	out := []PluginDoctorReport{}
	for _, status := range statuses {
		if id != "" && status.ID != id {
			continue
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		report := PluginDoctorReport{PluginStatus: status, InstanceDigest: library.EffectiveDigest(status.MachineParserEntry)}
		if status.ConfigStatus == "invalid" || status.ConfigStatus == "incomplete" {
			report.addFail("configuration", "", "", fmt.Errorf("parser %q configuration is %s", status.ID, status.ConfigStatus))
			out = append(out, report)
			continue
		}
		plugin, err := s.parserConfig.runtimePlugin(status.ID, status.MachineParserEntry)
		if err != nil {
			return nil, err
		}
		execPath, err := doctorExecutable(plugin)
		if err != nil {
			report.addFail("entry", "", "", err)
			report.appendStaticChecks()
		} else {
			report.Executable = execPath
			report.addCheck("entry", "", "", "pass", "")
			if !runCheck {
				report.appendStaticChecks()
			} else if plugin, err = s.authorizedPlugin(ctx, status.ID, parserSelection{ID: status.ID, Explicit: true}); err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				report.addFail("authorization", "", "", err)
			} else if err := runDoctorChecks(ctx, plugin, &report); err != nil {
				return nil, err
			}
		}
		report.Ran = report.ApplicableRan > 0
		report.OK = true
		for _, check := range report.Checks {
			if check.Status == "fail" {
				report.OK = false
				break
			}
		}
		out = append(out, report)
	}
	if id != "" && len(out) == 0 {
		return nil, fmt.Errorf("parser %q not registered", id)
	}
	return out, nil
}

func runDoctorChecks(ctx context.Context, plugin *parser.FileBatchPlugin, report *PluginDoctorReport) error {
	caps := normalizedCapabilities(report.Capabilities)
	hasOCR := slices.Contains(caps, "ocr")
	hasText := slices.Contains(caps, "text")
	hasLayout := slices.Contains(caps, "layout")
	ocrOnly := hasOCR && !hasText && !hasLayout
	for _, ext := range normalizedExtensions(report.Extensions) {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch ext {
		case ".txt":
			if err := runTextFixture(ctx, plugin, report, "txt", ext, parser.DoctorTXT()); err != nil {
				return err
			}
		case ".md", ".markdown":
			if err := runTextFixture(ctx, plugin, report, "markdown", ext, parser.DoctorMarkdown()); err != nil {
				return err
			}
		case ".docx":
			if err := runTextFixture(ctx, plugin, report, "docx", ext, parser.DoctorDOCX()); err != nil {
				return err
			}
		case ".epub":
			if err := runTextFixture(ctx, plugin, report, "epub", ext, parser.DoctorEPUB()); err != nil {
				return err
			}
		case ".pdf":
			if err := runPDFFixtures(ctx, plugin, report, hasOCR, ocrOnly); err != nil {
				return err
			}
		default:
			report.addCheck("ext:"+ext, ext, "", "untested", "no built-in fixture for this extension")
		}
	}
	covered := map[string]bool{}
	for _, check := range report.Checks {
		if check.Capability != "" {
			covered[check.Capability] = true
		}
	}
	for _, capability := range caps {
		if !covered[capability] {
			report.addCheck("cap:"+capability, "", capability, "untested", "no built-in fixture exercises this capability")
		}
	}
	return nil
}

func runTextFixture(ctx context.Context, plugin *parser.FileBatchPlugin, report *PluginDoctorReport, name, ext string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	report.ApplicableRan++
	doc, err := parseDoctorDocument(ctx, plugin, ext, data)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		report.addCheck(name, ext, "text", "fail", err.Error())
		return nil
	}
	text := documentText(doc)
	if text == "" {
		report.addCheck(name, ext, "text", "fail", "fixture produced empty text")
		return nil
	}
	report.addCheck(name, ext, "text", "pass", fmt.Sprintf("parsed %d characters", len([]rune(text))))
	return nil
}

func runPDFFixtures(ctx context.Context, plugin *parser.FileBatchPlugin, report *PluginDoctorReport, hasOCR, ocrOnly bool) error {
	if ocrOnly {
		report.addCheck("pdf_digital", ".pdf", "text", "skipped", "plugin declares OCR-only capability")
	} else if err := runPDFFixture(ctx, plugin, report, false); err != nil {
		return err
	}
	if hasOCR {
		return runPDFFixture(ctx, plugin, report, true)
	}
	report.addCheck("pdf_scan", ".pdf", "ocr", "skipped", "plugin does not declare ocr capability")
	return nil
}

func runPDFFixture(ctx context.Context, plugin *parser.FileBatchPlugin, report *PluginDoctorReport, scan bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name, capability, want := "pdf_digital", "text", parser.DoctorDigitalText
	if scan {
		name, capability, want = "pdf_scan", "ocr", "SCAN TEST"
	}
	report.ApplicableRan++
	doc, err := parseDoctorDocument(ctx, plugin, ".pdf", parser.DoctorPDF(scan))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		report.addCheck(name, ".pdf", capability, "fail", err.Error())
		return nil
	}
	text := documentText(doc)
	if text == "" {
		report.addCheck(name, ".pdf", capability, "fail", "fixture produced empty text")
		return nil
	}
	if !hasPageLocation(doc, 1) {
		report.addCheck(name, ".pdf", capability, "fail", "missing valid page location for page 1")
		return nil
	}
	if scan {
		report.ScanOK = true
		if strings.Contains(strings.ToUpper(text), strings.ToUpper(want)) {
			report.addCheck(name, ".pdf", capability, "pass", "recognized SCAN TEST on page 1")
		} else {
			report.addCheck(name, ".pdf", capability, "warning", "OCR text is non-empty with valid locations but did not contain SCAN TEST")
		}
		return nil
	}
	report.DigitalOK = true
	report.addCheck(name, ".pdf", capability, "pass", fmt.Sprintf("extracted %d characters with page location", len([]rune(text))))
	return nil
}

func parseDoctorDocument(ctx context.Context, p *parser.FileBatchPlugin, ext string, data []byte) (*model.CanonicalDocument, error) {
	dir, err := os.MkdirTemp("", "ardea-doctor-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	ext = normalizeExtension(ext)
	path := filepath.Join(dir, "sample"+ext)
	if err = os.WriteFile(path, data, 0600); err != nil {
		return nil, err
	}
	return p.Parse(ctx, parser.ParseOptions{SourcePath: path})
}

func documentText(doc *model.CanonicalDocument) string {
	if doc == nil {
		return ""
	}
	var text strings.Builder
	for _, b := range doc.Blocks {
		part := strings.TrimSpace(b.RawText)
		if part == "" {
			continue
		}
		if text.Len() > 0 {
			text.WriteByte(' ')
		}
		text.WriteString(part)
	}
	return text.String()
}

func hasPageLocation(doc *model.CanonicalDocument, page int) bool {
	if doc == nil {
		return false
	}
	for _, b := range doc.Blocks {
		for _, loc := range b.Locations {
			if loc.PageIndex == page {
				return true
			}
		}
	}
	return false
}

func (s *Service) updatePlugins(ctx context.Context, mutate func(*library.MachinePluginsConfig) error) error {
	mgr, err := s.parserConfig.manager()
	if err != nil {
		return err
	}
	if err := library.UpdateMachinePlugins(ctx, mgr.ConfigPath, func(cfg *library.MachinePluginsConfig) error {
		if err := library.BindPluginsStore(mgr.ConfigPath, mgr.StoreDir); err != nil {
			return err
		}
		return mutate(cfg)
	}); err != nil {
		return err
	}
	return s.reloadPlugins(ctx)
}

// Release the machine lock before synchronizing reload with AddBook snapshots.
func (s *Service) reloadPlugins(ctx context.Context) error {
	unlock, err := library.AcquireLockWait(ctx, s.Lib.Root, 0)
	if err != nil {
		return fmt.Errorf("plugins.toml saved but reload blocked: %w", err)
	}
	defer unlock()
	if err := s.ReloadConfig(); err != nil {
		return fmt.Errorf("plugins.toml saved but reload failed: %w", err)
	}
	return nil
}

func (s *Service) RegisterManualPlugin(ctx context.Context, id string, entry library.MachineParserEntry) error {
	mgr, err := s.parserConfig.manager()
	if err != nil {
		return err
	}
	if err := mgr.RegisterManualPlugin(ctx, id, entry); err != nil {
		return err
	}
	return s.reloadPlugins(ctx)
}

func (s *Service) GetPluginSettings(ctx context.Context, id string) (*plugins.SettingsView, error) {
	mgr, err := s.parserConfig.manager()
	if err != nil {
		return nil, err
	}
	return mgr.GetSettingsView(ctx, id)
}

func (s *Service) SavePluginSettings(ctx context.Context, id string, input plugins.SaveSettingsInput) (*plugins.SettingsView, error) {
	mgr, err := s.parserConfig.manager()
	if err != nil {
		return nil, err
	}
	view, err := mgr.SaveSettings(ctx, id, input)
	if err != nil {
		return nil, err
	}
	return view, s.reloadPlugins(ctx)
}

type PluginGrantExpectation struct {
	ExpectedDigest      string
	ExpectedConfigRev   int
	ExpectedTrustDigest string
}

func (s *Service) GrantLibraryPluginAutoScoped(ctx context.Context, id, purpose, scope string, expected PluginGrantExpectation) error {
	return s.updatePlugins(ctx, func(cfg *library.MachinePluginsConfig) error {
		entry, ok := cfg.Parsers[id]
		if !ok || library.EffectiveDigest(entry) != expected.ExpectedDigest || entry.ConfigRev != expected.ExpectedConfigRev || entry.ConfigTrustDigest != expected.ExpectedTrustDigest {
			return fmt.Errorf("parser %q or its configuration changed before authorization", id)
		}
		if entry.ConfigStatus == "incomplete" || entry.ConfigStatus == "invalid" {
			return fmt.Errorf("parser %q configuration is %s", id, entry.ConfigStatus)
		}
		if strings.TrimSpace(scope) == "" {
			return fmt.Errorf("missing authorization scope")
		}
		return library.GrantAutoScoped(cfg, s.Lib.Root, id, purpose, scope)
	})
}

func (s *Service) changePlugin(ctx context.Context, id string, change func(*library.MachineParserEntry)) error {
	return s.updatePlugins(ctx, func(cfg *library.MachinePluginsConfig) error {
		e, ok := cfg.Parsers[id]
		if !ok {
			return fmt.Errorf("parser %q not registered", id)
		}
		change(&e)
		cfg.Parsers[id] = e
		return nil
	})
}

func (s *Service) SetPluginEnabled(ctx context.Context, id string, enabled bool) error {
	return s.changePlugin(ctx, id, func(e *library.MachineParserEntry) { e.Enabled = &enabled })
}

func (s *Service) SetPluginAllowAuto(ctx context.Context, id string, allow bool) error {
	return s.changePlugin(ctx, id, func(e *library.MachineParserEntry) { e.AllowAuto = allow })
}

func (s *Service) GrantLibraryPluginAuto(ctx context.Context, id, purpose string) error {
	return s.updatePlugins(ctx, func(cfg *library.MachinePluginsConfig) error {
		return library.GrantAuto(cfg, s.Lib.Root, id, purpose)
	})
}

func (s *Service) RevokeLibraryPluginAuto(ctx context.Context, id, purpose string) error {
	return s.updatePlugins(ctx, func(cfg *library.MachinePluginsConfig) error {
		path, identity, err := library.DirectoryIdentity(s.Lib.Root)
		if err != nil {
			return err
		}
		cfg.AutoGrants = slices.DeleteFunc(cfg.AutoGrants, func(g library.AutoGrant) bool {
			return g.LibraryPath == path && g.LibraryIdentity == identity && g.PluginID == id && g.Purpose == purpose
		})
		return nil
	})
}

func (s *Service) RemovePlugin(ctx context.Context, id string) error {
	mgr, err := s.parserConfig.manager()
	if err != nil {
		return err
	}
	if err := mgr.RemovePlugin(ctx, id); err != nil {
		return err
	}
	return s.reloadPlugins(ctx)
}

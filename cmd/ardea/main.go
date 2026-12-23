package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Lan-zk/ardea/internal/api"
	"github.com/Lan-zk/ardea/internal/configimport"
	"github.com/Lan-zk/ardea/internal/export"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/mcp"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/plugins"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/workspace"
)

type cliOptions struct {
	libraryDir string
	jsonOutput bool
}

func newRootCmd() *cobra.Command {
	opts := &cliOptions{}

	root := &cobra.Command{
		Use:   "ardea",
		Short: "Ardea — local-first personal book library knowledge engine",
	}
	root.PersistentFlags().StringVarP(&opts.libraryDir, "library", "L", ".", "Path to Ardea library directory")
	root.PersistentFlags().BoolVar(&opts.jsonOutput, "json", false, "Output structured JSON")

	root.AddCommand(
		newInitCmd(opts),
		newAddCmd(opts),
		newPluginsCmd(opts),
		newSearchCmd(opts),
		newReadCmd(opts),
		newReindexCmd(opts),
		newBooksCmd(opts),
		newBuildCmd(opts),
		newMapCmd(opts),
		newMindmapCmd(opts),
		newMatrixCmd(opts),
		newSyntopicalCmd(opts),
		newImpactCmd(opts),
		newWikiCmd(opts),
		newQueryCmd(opts),
		newLintCmd(opts),
		newServeCmd(opts),
		newMCPCmd(opts),
		newExportCmd(opts),
		newConfigCmd(opts),
	)
	return root
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func newEngine(svc *service.Service) *pipeline.Engine {
	return pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, svc.Provider, svc.Budget)
}

type scopeFlags struct {
	tags        []string
	anyTags     []string
	excludeTags []string
	profiles    []string
}

func (f *scopeFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringSliceVar(&f.tags, "tag", nil, "Filter by tag (repeat for AND; hierarchical prefix matches descendants)")
	cmd.Flags().StringSliceVar(&f.anyTags, "any-tag", nil, "Filter by any tag (OR)")
	cmd.Flags().StringSliceVar(&f.excludeTags, "exclude-tag", nil, "Exclude books carrying this tag (repeatable)")
	cmd.Flags().StringSliceVar(&f.profiles, "profile", nil, "Filter by profile")
}

func (f scopeFlags) scope() model.Scope {
	return model.NormalizeScope(model.Scope{
		TagsAll:     f.tags,
		TagsAny:     f.anyTags,
		ExcludeTags: f.excludeTags,
		Profiles:    f.profiles,
	})
}

func resolveScopeBookIDs(ctx context.Context, svc *service.Service, scope model.Scope, bookIDs []string) ([]string, error) {
	if scope.IsEmpty() {
		return bookIDs, nil
	}
	ids, err := svc.ResolveScope(ctx, scope)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("no books match the requested scope")
	}
	if len(bookIDs) > 0 {
		allowed := make(map[string]bool, len(ids))
		for _, id := range ids {
			allowed[id] = true
		}
		var merged []string
		for _, id := range bookIDs {
			if allowed[id] {
				merged = append(merged, id)
			}
		}
		if len(merged) == 0 {
			return nil, fmt.Errorf("no books match the requested scope")
		}
		return merged, nil
	}
	return ids, nil
}

func newInitCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "init [dir]",
		Short: "Initialize a new Ardea library directory",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := opts.libraryDir
			if len(args) == 1 {
				target = args[0]
			}
			res, err := library.Init(target)
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(res)
			}
			fmt.Printf("Initialized Ardea library at %s (%d files created)\n", res.Root, len(res.CreatedFiles))
			return nil
		},
	}
}

func newAddCmd(opts *cliOptions) *cobra.Command {
	var (
		parserName string
		title      string
		author     string
		genre      string
		reparse    bool
	)
	cmd := &cobra.Command{
		Use:   "add <path...>",
		Short: "Import and index book files into the library (zero LLM tokens)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir)
			if err != nil {
				return err
			}
			defer svc.Close()

			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			var progress func(int, string)
			if !opts.jsonOutput {
				progress = func(percent int, msg string) { fmt.Fprintf(cmd.ErrOrStderr(), "[%3d%%] %s\n", percent, msg) }
			}
			var results []*service.AddResult
			for _, p := range args {
				if err := ctx.Err(); err != nil {
					return err
				}
				if progress != nil {
					progress(0, p)
				}
				res, err := svc.AddBook(ctx, p, service.AddOptions{
					ProgressFn: progress,
					Parser:     parserName,
					Title:      title,
					Author:     author,
					Genre:      genre,
					Reparse:    reparse,
				})
				if err != nil {
					return err
				}
				results = append(results, res)
				if !opts.jsonOutput {
					progress(100, res.Title)
					if res.Skipped {
						fmt.Printf("[skipped] %s (%s) already indexed\n", res.Title, res.BookID)
					} else {
						fmt.Printf("[added] %s (%s) — %d sections, %d blocks, %d footnotes, %d chars\n",
							res.Title, res.BookID, res.Sections, res.Blocks, res.Footnotes, res.CharCount)
						if res.ReboundAnchors > 0 || res.NeedsReviewAnchors > 0 || res.OrphanedAnchors > 0 {
							fmt.Printf("  anchors migrated: %d rebound, %d needs_review, %d orphaned\n", res.ReboundAnchors, res.NeedsReviewAnchors, res.OrphanedAnchors)
						}
						for _, w := range res.Warnings {
							fmt.Printf("  warning: %s\n", w)
						}
					}
				}
			}
			if opts.jsonOutput {
				return printJSON(results)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&parserName, "parser", "auto", "Parser to use (auto|markdown|txt|epub|pdfium|<plugin>)")
	cmd.Flags().StringVar(&title, "title", "", "Override book title")
	cmd.Flags().StringVar(&author, "author", "", "Override book author")
	cmd.Flags().StringVar(&genre, "genre", "", "Assign book genre")
	cmd.Flags().BoolVar(&reparse, "reparse", false, "Force re-parse even if source hash is already indexed")
	return cmd
}

func newSearchCmd(opts *cliOptions) *cobra.Command {
	var (
		mode    string
		bookIDs []string
		genres  []string
		limit   int
		scope   scopeFlags
	)
	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Search across the book library (lexical, semantic, or hybrid RRF)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir)
			if err != nil {
				return err
			}
			defer svc.Close()

			scopeVal := scope.scope()
			hits, err := svc.Search(context.Background(), storage.SearchQuery{
				Query:   strings.Join(args, " "),
				Mode:    storage.SearchMode(mode),
				BookIDs: bookIDs,
				Genres:  genres,
				Scope:   scopeVal,
				Limit:   limit,
			})
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(hits)
			}
			if len(hits) == 0 {
				fmt.Println("No matches found.")
				return nil
			}
			for i, h := range hits {
				loc := h.BookID
				if h.BlockID != "" {
					loc = h.BlockID
				} else if h.SectionID != "" {
					loc = h.SectionID
				}
				fmt.Printf("%2d. [%s | %.4f] %s (%s %s)\n    %s\n",
					i+1, h.Source, h.Score, h.BookTitle, loc, h.PageLabel, strings.TrimSpace(h.Snippet))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&mode, "mode", "hybrid", "Search mode: lexical|semantic|hybrid")
	cmd.Flags().StringSliceVar(&bookIDs, "book", nil, "Filter by book_id")
	cmd.Flags().StringSliceVar(&genres, "genre", nil, "Filter by genre")
	cmd.Flags().IntVar(&limit, "limit", 10, "Maximum results to return")
	scope.register(cmd)
	return cmd
}

func newReadCmd(opts *cliOptions) *cobra.Command {
	var window int
	cmd := &cobra.Command{
		Use:   "read <anchor_id|book_id:seq|block_id>",
		Short: "Read a passage with its attribution window and footnotes",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir, service.WithSkipBleve())
			if err != nil {
				return err
			}
			defer svc.Close()

			win, err := svc.Read(context.Background(), args[0], window)
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(win)
			}
			fmt.Printf("《%s》", win.Book.Title)
			if len(win.Section.HeadingPath) > 0 {
				fmt.Printf(" — %s", strings.Join(win.Section.HeadingPath, " / "))
			}
			if win.Target.PageLabel != "" {
				fmt.Printf(" (%s)", win.Target.PageLabel)
			}
			fmt.Println("\n---")
			for _, b := range win.Before {
				fmt.Printf("  %s\n", b.RawText)
			}
			fmt.Printf("> [%d] %s\n", win.Target.Seq, win.Target.RawText)
			for _, a := range win.After {
				fmt.Printf("  %s\n", a.RawText)
			}
			if len(win.Footnotes) > 0 {
				fmt.Println("\nFootnotes:")
				for _, fn := range win.Footnotes {
					fmt.Printf("  - %s\n", fn.RawText)
				}
			}
			if len(win.Backlinks) > 0 {
				fmt.Println("\nReferenced by Wiki:")
				for _, bl := range win.Backlinks {
					fmt.Printf("  - [[%s]] (%s)\n", bl.WikiSlug, bl.WikiTitle)
				}
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&window, "window", -1, "Number of surrounding context blocks")
	return cmd
}

func newReindexCmd(opts *cliOptions) *cobra.Command {
	var reembed bool
	cmd := &cobra.Command{
		Use:   "reindex",
		Short: "Replay verified local shards and rebuild indexes offline (no model calls)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir, service.WithSkipAllIndexes())
			if err != nil {
				return err
			}
			defer svc.Close()

			if _, err := workspace.MigrateLegacyWorkspace(svc.Lib.Root); err != nil {
				return err
			}
			res, err := svc.ReindexWithOptions(cmd.Context(), service.ReindexOptions{Reembed: reembed})
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(res)
			}
			fmt.Printf("Reindexed %d books (%d sections, %d anchors)\n",
				res.BooksIndexed, res.SectionsLoaded, res.AnchorsLoaded)
			return nil
		},
	}
	cmd.Flags().BoolVar(&reembed, "reembed", false, "Regenerate vectors from existing cards and Doc-IR (may incur embedding charges, never runs Chat). For missing inputs, run ardea build.")
	return cmd
}

func newBooksCmd(opts *cliOptions) *cobra.Command {
	booksCmd := &cobra.Command{
		Use:   "books",
		Short: "Manage books in the library",
	}
	lsCmd := &cobra.Command{
		Use:   "ls",
		Short: "List registered books",
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir, service.WithSkipBleve())
			if err != nil {
				return err
			}
			defer svc.Close()

			books, err := svc.Meta.ListBooks(context.Background())
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(books)
			}
			for _, b := range books {
				fmt.Printf("%s\t%s\t%s\n", b.BookID, b.Format, b.Title)
			}
			return nil
		},
	}
	rmCmd := &cobra.Command{
		Use:   "rm <book_id>",
		Short: "Remove a book and its derived index/build artifacts",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir)
			if err != nil {
				return err
			}
			defer svc.Close()

			res, err := svc.RemoveBook(context.Background(), args[0])
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(res)
			}
			fmt.Printf("[removed] %s (%s)\n", res.Title, res.BookID)
			if res.WikiPageArchived {
				fmt.Printf("  archived source wiki page: wiki/.archive/sources/%s.md\n", res.BookID)
			} else if res.WikiPagePreserved {
				fmt.Printf("  preserved human-edited source wiki page: wiki/sources/%s.md\n", res.BookID)
			}
			return nil
		},
	}
	var (
		tagValues []string
		profile   string
		clearTags bool
	)
	tagCmd := &cobra.Command{
		Use:   "tag <book_id>",
		Short: "Set human classification tags/profile for a book",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("tag") && !cmd.Flags().Changed("profile") && !clearTags {
				return fmt.Errorf("specify --tag, --profile, or --clear-tags")
			}
			svc, err := service.Open(opts.libraryDir)
			if err != nil {
				return err
			}
			defer svc.Close()

			ctx := context.Background()
			bookID := args[0]
			entry, ok := svc.Lib.Books.Books[bookID]
			if !ok {
				if b, err := svc.Meta.GetBook(ctx, bookID); err == nil {
					entry = svc.Lib.Classification(bookID, b.Genre)
				}
			}
			c := model.BookClassification{Profile: entry.Profile, Tags: entry.Tags, ParserHint: entry.ParserHint}
			if cmd.Flags().Changed("profile") {
				c.Profile = profile
			}
			if clearTags {
				c.Tags = nil
			}
			if cmd.Flags().Changed("tag") {
				c.Tags = tagValues
			}
			if err := svc.SetBookClassification(ctx, bookID, c); err != nil {
				return err
			}
			book, err := svc.Meta.GetBook(ctx, bookID)
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(book)
			}
			fmt.Printf("[tagged] %s (%s): profile=%s tags=%s\n", book.Title, book.BookID, book.Profile, strings.Join(book.Tags, ", "))
			return nil
		},
	}
	tagCmd.Flags().StringSliceVar(&tagValues, "tag", nil, "Tag to assign (repeatable)")
	tagCmd.Flags().StringVar(&profile, "profile", "", "Profile to assign")
	tagCmd.Flags().BoolVar(&clearTags, "clear-tags", false, "Clear existing tags")
	booksCmd.AddCommand(lsCmd, rmCmd, tagCmd)
	return booksCmd
}

func newBuildCmd(opts *cliOptions) *cobra.Command {
	var (
		mode        string
		budget      float64
		dryRun      bool
		bookIDs     []string
		concurrency int
		force       bool
		scope       scopeFlags
	)
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Run LLM-Wiki S1-S4 pipeline (cards, concept merge, map, wiki pages)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.EqualFold(strings.TrimSpace(mode), "preview") {
				fmt.Fprintln(os.Stderr, "[notice] build mode 'preview' is deprecated; use 'inspect' instead")
			}
			var svcOpts []service.Option
			if budget > 0 {
				svcOpts = append(svcOpts, service.WithBudget(budget))
			}
			svc, err := service.Open(opts.libraryDir, svcOpts...)
			if err != nil {
				return err
			}
			defer svc.Close()

			ctx := context.Background()
			resolvedBooks, err := resolveScopeBookIDs(ctx, svc, scope.scope(), bookIDs)
			if err != nil {
				return err
			}
			res, err := newEngine(svc).RunBuild(ctx, pipeline.BuildOptions{
				Mode:         mode,
				BudgetUSD:    budget,
				DryRun:       dryRun,
				BookIDs:      resolvedBooks,
				Concurrency:  concurrency,
				ForceRebuild: force,
				ProgressFn: func(stage string, done, total int, msg string) {
					if !opts.jsonOutput {
						fmt.Fprintf(os.Stderr, "[%s %d/%d] %s\n", stage, done, total, msg)
					}
				},
			})
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(res)
			}
			if res.DryRun != nil {
				fmt.Printf("Dry-run estimate: %d books, %d sections, ~%d prompt tokens, ~%d completion tokens, ~$%.4f USD\n",
					res.DryRun.Books, res.DryRun.SectionsSelected, res.DryRun.EstimatedPromptTokens, res.DryRun.EstimatedCompletionTokens, res.DryRun.EstimatedUSD)
				return nil
			}
			fmt.Printf("Build complete: %d cards, %d concepts, %d topics, %d wiki pages (%d human-preserved sections), spent $%.4f\n",
				res.CardsCreated, res.ConceptsCount, res.TopicsCount, res.PagesWritten, res.HumanPreserved, res.SpentUSD)
			return nil
		},
	}
	cmd.Flags().StringVar(&mode, "mode", "full", "Build mode: inspect|full|deep (preview accepted as legacy alias for inspect)")
	cmd.Flags().Float64Var(&budget, "budget", 0, "Maximum USD budget override (<=0 uses ardea.toml default)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Estimate token and USD cost without calling LLM")
	cmd.Flags().StringSliceVar(&bookIDs, "book", nil, "Limit build to specific book_id(s)")
	cmd.Flags().IntVar(&concurrency, "concurrency", 0, "Max concurrent S1 section workers")
	cmd.Flags().BoolVar(&force, "force", false, "Force full Wiki recompilation")
	scope.register(cmd)
	return cmd
}

func newMapCmd(opts *cliOptions) *cobra.Command {
	var depth int
	cmd := &cobra.Command{
		Use:   "map",
		Short: "Display the hierarchical knowledge map",
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir, service.WithSkipBleve())
			if err != nil {
				return err
			}
			defer svc.Close()

			tree, err := newEngine(svc).LoadMap(context.Background())
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(tree)
			}
			if len(tree.Topics) == 0 {
				fmt.Println("Knowledge map is empty. Run `ardea build` first.")
				return nil
			}
			for _, topic := range tree.Topics {
				fmt.Printf("● %s — %s\n", topic.Title, topic.Intro)
				if depth >= 2 {
					for _, sub := range topic.Subtopics {
						fmt.Printf("  ├─ %s (%d concepts)\n", sub.Title, len(sub.ConceptIDs))
						if depth >= 3 {
							for _, cid := range sub.ConceptIDs {
								fmt.Printf("  │  └─ %s\n", cid)
							}
						}
					}
				}
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&depth, "depth", 2, "Tree display depth (1-3)")
	return cmd
}

func newWikiCmd(opts *cliOptions) *cobra.Command {
	wikiCmd := &cobra.Command{
		Use:   "wiki",
		Short: "Browse and rebuild compiled Wiki pages",
	}
	lsCmd := &cobra.Command{
		Use:   "ls",
		Short: "List all Wiki pages",
		RunE: func(cmd *cobra.Command, args []string) error {
			lib, err := library.Open(opts.libraryDir)
			if err != nil {
				return err
			}
			pages, err := pipeline.ListWikiPages(lib)
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(pages)
			}
			for _, p := range pages {
				lockTag := ""
				if p.Frontmatter.Locked {
					lockTag = " [locked]"
				}
				fmt.Printf("%-10s %-24s %s%s\n", p.Frontmatter.PageType, p.Slug, p.Frontmatter.Title, lockTag)
			}
			return nil
		},
	}
	showCmd := &cobra.Command{
		Use:   "show <slug>",
		Short: "Display a Wiki page by slug",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			lib, err := library.Open(opts.libraryDir)
			if err != nil {
				return err
			}
			page, err := pipeline.ReadWikiPage(lib, args[0])
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(page)
			}
			fmt.Print(page.RawMarkdown)
			return nil
		},
	}
	rebuildCmd := &cobra.Command{
		Use:   "rebuild <slug>",
		Short: "Force full recompilation of a single Wiki page (preserving human-edited sections)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir)
			if err != nil {
				return err
			}
			defer svc.Close()

			page, err := newEngine(svc).RebuildWikiPage(context.Background(), args[0])
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(page)
			}
			fmt.Printf("Rebuilt wiki page %s (%s)\n", page.Slug, page.RelPath)
			return nil
		},
	}
	wikiCmd.AddCommand(lsCmd, showCmd, rebuildCmd)
	return wikiCmd
}

func newQueryCmd(opts *cliOptions) *cobra.Command {
	var (
		bookIDs   []string
		save      bool
		saveSlug  string
		pageType  string
		maxWindow int
		scope     scopeFlags
	)
	cmd := &cobra.Command{
		Use:   "query <question>",
		Short: "Ask a cross-book question grounded in Wiki pages, cards, and attribution windows",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir)
			if err != nil {
				return err
			}
			defer svc.Close()

			ctx := context.Background()
			res, err := newEngine(svc).Query(ctx, pipeline.QueryOptions{
				Question: strings.Join(args, " "), BookIDs: bookIDs, Scope: scope.scope(),
				Save:      save || saveSlug != "",
				SaveSlug:  saveSlug,
				PageType:  pageType,
				MaxWindow: maxWindow,
			})
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(res)
			}
			fmt.Println(res.Answer)
			if res.SavedPath != "" {
				fmt.Printf("\nSaved to %s (slug: %s)\n", res.SavedPath, res.SavedSlug)
			}
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&bookIDs, "book", nil, "Filter query evidence to specific book IDs")
	cmd.Flags().BoolVar(&save, "save", false, "Save the grounded answer as a synthesis/question Wiki page")
	cmd.Flags().StringVar(&saveSlug, "slug", "", "Custom slug when saving the Wiki page (implies --save)")
	cmd.Flags().StringVar(&pageType, "type", "synthesis", "Saved page type: synthesis|question")
	cmd.Flags().IntVar(&maxWindow, "window", 1, "Attribution window size around cited blocks")
	scope.register(cmd)
	return cmd
}

func newLintCmd(opts *cliOptions) *cobra.Command {
	var (
		deep           bool
		counterfactual bool
	)
	cmd := &cobra.Command{
		Use:   "lint",
		Short: "Check Wiki integrity (0-token anchor/quote/link check, or --deep/--counterfactual stance audit)",
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir, service.WithSkipBleve())
			if err != nil {
				return err
			}
			defer svc.Close()

			rep, err := newEngine(svc).Lint(context.Background(), pipeline.LintOptions{
				Deep:           deep,
				Counterfactual: counterfactual,
			})
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(rep)
			}
			fmt.Printf("Checked %d pages, %d anchors: %d errors, %d warnings\n",
				rep.PagesChecked, rep.AnchorsChecked, rep.ErrorCount, rep.WarningCount)
			for _, iss := range rep.Issues {
				fmt.Printf("  [%s] %s (%s:%d): %s\n", iss.Severity, iss.Kind, iss.File, iss.Line, iss.Message)
			}
			if len(rep.CoverageGaps) > 0 {
				fmt.Println("\nCoverage Gaps:")
				for _, g := range rep.CoverageGaps {
					fmt.Printf("  - %s\n", g)
				}
			}
			if rep.ErrorCount > 0 {
				return fmt.Errorf("lint failed with %d error(s)", rep.ErrorCount)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&deep, "deep", false, "Run LLM deep stance-inversion audit on high-risk contrastive citations")
	cmd.Flags().BoolVar(&counterfactual, "counterfactual", false, "Run second-pass adversarial counterfactual stance audit")
	return cmd
}

func newServeCmd(opts *cliOptions) *cobra.Command {
	var (
		addr     string
		unixSock string
	)
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start local HTTP JSON + SSE daemon API",
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir)
			if err != nil {
				return err
			}
			defer svc.Close()

			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			srv := api.NewServer(svc)
			return srv.ListenAndServe(ctx, addr, unixSock)
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "127.0.0.1:7331", "TCP listen address")
	cmd.Flags().StringVar(&unixSock, "unix", "", "Optional Unix domain socket path")
	return cmd
}

func newMCPCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Run stateless stdio JSON-RPC 2.0 MCP server for external agents",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir)
			if err != nil {
				return err
			}
			defer svc.Close()

			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			srv := mcp.NewServer(svc)
			return srv.Serve(ctx, os.Stdin, os.Stdout)
		},
	}
}

func newExportCmd(opts *cliOptions) *cobra.Command {
	var (
		format string
		outDir string
		scope  scopeFlags
	)
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export Wiki and citations to Obsidian vault or self-contained static HTML site",
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir, service.WithSkipBleve())
			if err != nil {
				return err
			}
			defer svc.Close()

			ctx := context.Background()
			var exportOpts []any
			if scopeVal := scope.scope(); !scopeVal.IsEmpty() {
				ids, err := svc.ResolveScope(ctx, scopeVal)
				if err != nil {
					return err
				}
				if ids == nil {
					ids = []string{}
				}
				exportOpts = append(exportOpts, export.ExportOptions{BookIDs: ids})
			}
			var res *export.ExportResult
			switch strings.ToLower(strings.TrimSpace(format)) {
			case "obsidian", "md":
				res, err = export.ExportObsidian(ctx, svc.Lib, svc.Meta, outDir, exportOpts...)
			case "html":
				res, err = export.ExportHTML(ctx, svc.Lib, svc.Meta, outDir, exportOpts...)
			default:
				return fmt.Errorf("unsupported export format %q (use obsidian or html)", format)
			}
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(res)
			}
			fmt.Printf("Exported %d pages (%d files) in %s format to %s\n",
				res.PagesExported, res.FilesWritten, res.Format, res.OutDir)
			return nil
		},
	}
	cmd.Flags().StringVar(&format, "format", "obsidian", "Export format: obsidian|html")
	cmd.Flags().StringVar(&outDir, "out", "./export", "Output directory")
	scope.register(cmd)
	return cmd
}

func newConfigCmd(opts *cliOptions) *cobra.Command {
	cfgCmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect, import (from Magpie), and test model configuration",
	}

	showCmd := &cobra.Command{
		Use:   "show",
		Short: "Show current library model configuration (API keys redacted)",
		RunE: func(cmd *cobra.Command, args []string) error {
			lib, err := library.Open(opts.libraryDir)
			if err != nil {
				return err
			}
			redacted := lib.Config
			redacted.LLM.APIKey = configimport.RedactKey(redacted.LLM.APIKey)
			redacted.Embedding.APIKey = configimport.RedactKey(redacted.Embedding.APIKey)
			if opts.jsonOutput {
				return printJSON(redacted)
			}
			fmt.Printf("Library: %s (%s)\n", lib.Config.Library.Name, lib.Root)
			fmt.Printf("LLM:     base_url=%s fast=%s strong=%s key=%s\n",
				redacted.LLM.BaseURL, redacted.LLM.FastModel, redacted.LLM.StrongModel, redacted.LLM.APIKey)
			fmt.Printf("Embed:   provider=%s base_url=%s model=%s dim=%d\n",
				redacted.Embedding.Provider, redacted.Embedding.BaseURL, redacted.Embedding.Model, redacted.Embedding.Dimension)
			fmt.Printf("Build:   mode=%s budget=$%.2f\n", redacted.Build.DefaultMode, redacted.Build.DefaultBudget)
			return nil
		},
	}

	var (
		sourceID    string
		fastModel   string
		strongModel string
		magpieDir   string
		listOnly    bool
	)
	importCmd := &cobra.Command{
		Use:   "import-magpie",
		Short: "Auto-discover and import LLM config from Magpie (~/.config/magpie)",
		RunE: func(cmd *cobra.Command, args []string) error {
			snap, err := configimport.DiscoverMagpie(magpieDir)
			if err != nil {
				return err
			}
			if listOnly {
				if opts.jsonOutput {
					return printJSON(snap)
				}
				for _, s := range snap.Sources {
					status := "offline"
					if s.Available {
						status = "ready"
					}
					fmt.Printf("%-14s [%s] %s (%s, %d models)\n", s.ID, status, s.Name, s.BaseURL, len(s.Models))
				}
				return nil
			}
			lib, err := library.Open(opts.libraryDir)
			if err != nil {
				return err
			}
			src, err := snap.FindSource(sourceID)
			if err != nil {
				return err
			}
			cfg, err := library.LoadDiskConfig(filepath.Join(lib.Root, "ardea.toml"))
			if err != nil {
				return err
			}
			configimport.ApplyMagpieSource(&cfg, src, fastModel, strongModel)
			if err := configimport.SaveConfigAtomic(lib.Root, cfg); err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(map[string]any{
					"source":    src.ID,
					"base_url":  cfg.LLM.BaseURL,
					"fast":      cfg.LLM.FastModel,
					"strong":    cfg.LLM.StrongModel,
					"embedding": cfg.Embedding.Provider + ":" + cfg.Embedding.Model,
				})
			}
			fmt.Printf("Imported Magpie source %q (%s)\n", src.Name, cfg.LLM.BaseURL)
			fmt.Printf("  fast_model:   %s\n", cfg.LLM.FastModel)
			fmt.Printf("  strong_model: %s\n", cfg.LLM.StrongModel)
			fmt.Printf("  embedding:    %s (%s)\n", cfg.Embedding.Provider, cfg.Embedding.Model)
			return nil
		},
	}
	importCmd.Flags().StringVar(&sourceID, "source", "", "Magpie source ID (gateway|<provider_id>)")
	importCmd.Flags().StringVar(&fastModel, "fast", "", "Override fast_model")
	importCmd.Flags().StringVar(&strongModel, "strong", "", "Override strong_model")
	importCmd.Flags().StringVar(&magpieDir, "dir", "", "Custom Magpie config directory")
	importCmd.Flags().BoolVar(&listOnly, "list", false, "List detected Magpie sources without saving")

	var testModel string
	testCmd := &cobra.Command{
		Use:   "test",
		Short: "Verify live LLM connectivity with a minimal probe request",
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir, service.WithSkipBleve())
			if err != nil {
				return err
			}
			defer svc.Close()

			m := strings.TrimSpace(testModel)
			if m == "" {
				m = svc.Lib.Config.LLM.FastModel
			}
			dur, reply, err := llm.ProbeConnection(context.Background(), svc.Provider, m)
			if opts.jsonOutput {
				res := map[string]any{
					"ok":         err == nil,
					"model":      m,
					"latency_ms": dur.Milliseconds(),
					"reply":      reply,
				}
				if err != nil {
					res["error"] = err.Error()
				}
				return printJSON(res)
			}
			if err != nil {
				return fmt.Errorf("probe %s failed (%s): %w", m, dur.Round(1e6), err)
			}
			fmt.Printf("Connection OK: model=%s latency=%s reply=%q\n", m, dur.Round(1e6), reply)
			return nil
		},
	}
	testCmd.Flags().StringVar(&testModel, "model", "", "Model to probe (defaults to llm.fast_model)")

	cfgCmd.AddCommand(showCmd, importCmd, testCmd)
	return cfgCmd
}

type cliExitError struct {
	code int
	msg  string
}

func (e *cliExitError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return fmt.Sprintf("exit status %d", e.code)
}

func (e *cliExitError) ExitCode() int { return e.code }

func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *cliExitError
	if errors.As(err, &exitErr) {
		return exitErr.code
	}
	if errors.Is(err, context.Canceled) {
		return 130
	}
	return 1
}

func main() {
	err := newRootCmd().Execute()
	if err == nil {
		return
	}
	var exitErr *cliExitError
	if !errors.As(err, &exitErr) || exitErr.msg != "" {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(exitCodeOf(err))
}

func newPluginsCmd(opts *cliOptions) *cobra.Command {
	group := &cobra.Command{Use: "plugins", Short: "Manage machine-local parser plugins"}
	var run bool
	doctorError := func(err error) error {
		if err == nil {
			return nil
		}
		if errors.Is(err, context.Canceled) {
			return &cliExitError{code: 130, msg: err.Error()}
		}
		return &cliExitError{code: 2, msg: err.Error()}
	}
	inspect := func(cmd *cobra.Command, args []string) error {
		// Static inspection needs policy only. Avoid opening indexes or loading executables.
		lib, err := library.Open(opts.libraryDir)
		if err != nil {
			if cmd.Name() == "list" {
				return err
			}
			return doctorError(err)
		}
		svc := &service.Service{Lib: lib}
		if cmd.Name() == "list" {
			items, err := svc.ListPlugins()
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(items)
			}
			for _, p := range items {
				fmt.Printf("%s\t%s %q\text=%v cap=%v auto=%t timeout=%ds env=%v ocr=%s target=%t profiles=%v by_ext=%v\n", p.ID, p.Command, p.Args, p.Extensions, p.Capabilities, p.AllowAuto, p.TimeoutSec, p.EnvPass, p.OCRFallback, p.OCRTarget, p.ByProfile, p.ByExt)
			}
			return nil
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		reports, err := svc.DoctorPlugins(ctx, strings.Join(args, ""), run)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				return &cliExitError{code: 130, msg: err.Error()}
			}
			return doctorError(err)
		}
		if opts.jsonOutput {
			if err := printJSON(reports); err != nil {
				return doctorError(err)
			}
		} else {
			for _, r := range reports {
				fmt.Printf("%s\tok=%t ran=%t executable=%s config=%s rev=%d", r.ID, r.OK, r.Ran, r.Executable, r.ConfigStatus, r.ConfigRev)
				if r.Ran {
					fmt.Printf(" digital=%t scan=%t", r.DigitalOK, r.ScanOK)
				}
				fmt.Println(" " + strings.Join(r.Errors, ", "))
			}
		}
		totalRan, failed := 0, false
		for _, r := range reports {
			totalRan += r.ApplicableRan
			if !r.OK {
				failed = true
			}
		}
		if run && totalRan == 0 {
			return &cliExitError{code: 2}
		}
		if failed {
			return &cliExitError{code: 1}
		}
		return nil
	}
	doctorArgs := func(cmd *cobra.Command, args []string) error {
		if err := cobra.MaximumNArgs(1)(cmd, args); err != nil {
			return &cliExitError{code: 2, msg: err.Error()}
		}
		return nil
	}
	doctor := &cobra.Command{Use: "doctor [id]", Args: doctorArgs, RunE: inspect}
	doctor.SilenceErrors = true
	doctor.SilenceUsage = true
	doctor.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return &cliExitError{code: 2, msg: err.Error()}
	})
	doctor.Flags().BoolVar(&run, "run", false, "Run capability fixtures (text, DOCX, EPUB, digital/scanned PDF) declared by the plugin")
	var replace, purge bool
	install := &cobra.Command{Use: "install <pkg>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		mgr, err := plugins.NewDefaultManager()
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		result, err := mgr.Install(ctx, args[0], plugins.InstallOptions{AllowReplace: replace})
		if err != nil {
			return err
		}
		if opts.jsonOutput {
			return printJSON(result)
		}
		fmt.Printf("installed %s %s (%s)\n", result.Manifest.ID, result.Manifest.Version, result.Instance)
		return nil
	}}
	install.Flags().BoolVar(&replace, "replace", false, "Replace an existing parser registration")
	uninstall := &cobra.Command{Use: "uninstall <id>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		mgr, err := plugins.NewDefaultManager()
		if err != nil {
			return err
		}
		if err := mgr.Uninstall(cmd.Context(), args[0], purge); err != nil {
			return err
		}
		if opts.jsonOutput {
			return printJSON(map[string]any{"id": args[0], "action": "uninstall", "purge_data": purge})
		}
		fmt.Printf("uninstalled %s\n", args[0])
		return nil
	}}
	uninstall.Flags().BoolVar(&purge, "purge-data", false, "Delete stored plugin data")
	var entry library.MachineParserEntry
	edit := func(cmd *cobra.Command, args []string) error {
		id := args[0]
		if err := library.ValidateParserID(id); err != nil {
			return err
		}
		mgr, err := plugins.NewDefaultManager()
		if err != nil {
			return err
		}
		switch cmd.Name() {
		case "register":
			if entry.TimeoutSec <= 0 {
				return fmt.Errorf("timeout must be positive")
			}
			err = mgr.RegisterManualPlugin(cmd.Context(), id, entry)
		case "remove":
			err = mgr.RemovePlugin(cmd.Context(), id)
		default:
			err = library.UpdateMachinePlugins(cmd.Context(), mgr.ConfigPath, func(cfg *library.MachinePluginsConfig) error {
				current, ok := cfg.Parsers[id]
				if !ok {
					return fmt.Errorf("unknown parser %q", id)
				}
				enabled := cmd.Name() == "enable"
				current.Enabled = &enabled
				cfg.Parsers[id] = current
				return nil
			})
		}
		if err != nil {
			return err
		}
		if opts.jsonOutput {
			return printJSON(map[string]string{"id": id, "action": cmd.Name()})
		}
		fmt.Printf("%s %s (%s)\n", cmd.Name(), id, mgr.ConfigPath)
		return nil
	}
	register := &cobra.Command{Use: "register <id> --command <cmd>", Args: cobra.ExactArgs(1), RunE: edit}
	f := register.Flags()
	f.StringVar(&entry.Command, "command", "", "Plugin executable")
	f.StringArrayVar(&entry.Args, "arg", nil, "Command argument (repeatable)")
	f.StringSliceVar(&entry.Extensions, "ext", nil, "Supported extension (repeatable)")
	f.StringSliceVar(&entry.Capabilities, "cap", nil, "Capability (repeatable)")
	f.BoolVar(&entry.AllowAuto, "allow-auto", false, "Allow automatic invocation")
	f.IntVar(&entry.TimeoutSec, "timeout", 1800, "Timeout in seconds")
	f.StringSliceVar(&entry.EnvPass, "env-pass", nil, "Environment variable to pass (repeatable)")
	group.AddCommand(newPluginConfigCmd(opts), install, uninstall, doctor, register, &cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: inspect})
	for _, action := range []string{"enable", "disable", "remove"} {
		group.AddCommand(&cobra.Command{Use: action + " <id>", Args: cobra.ExactArgs(1), RunE: edit})
	}
	return group
}

func newMindmapCmd(opts *cliOptions) *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use:   "mindmap <book_id>",
		Short: "Display or export a book's projected mindmap",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir, service.WithSkipBleve())
			if err != nil {
				return err
			}
			defer svc.Close()
			bk, err := svc.Meta.GetBook(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			mm, err := pipeline.LoadBookMindmap(svc.Lib, bk.BookID, bk.ActiveRevID)
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(mm)
			}
			switch strings.ToLower(strings.TrimSpace(format)) {
			case "", "summary":
				fmt.Printf("Mindmap: %s (lens=%s, %d nodes, %d edges)\n", mm.Title, mm.Lens, len(mm.Nodes), len(mm.Edges))
				for _, n := range mm.Nodes {
					fmt.Printf("- [%s | %s] %s\n", n.NodeKind, n.Display.Label, n.Title)
				}
			case "markmap":
				fmt.Print(export.ExportMindmapMarkmap(*mm))
			case "canvas":
				raw, err := export.ExportMindmapCanvas(*mm)
				if err != nil {
					return err
				}
				_, err = os.Stdout.Write(append(raw, '\n'))
				return err
			default:
				return fmt.Errorf("unsupported mindmap format %q (summary|markmap|canvas)", format)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&format, "format", "summary", "Output format: summary|markmap|canvas")
	return cmd
}

func newMatrixCmd(opts *cliOptions) *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use:   "matrix <book_id>",
		Short: "Display or export a book's projected 2D matrix",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir, service.WithSkipBleve())
			if err != nil {
				return err
			}
			defer svc.Close()
			bk, err := svc.Meta.GetBook(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			mx, err := pipeline.LoadBookMatrix(svc.Lib, bk.BookID, bk.ActiveRevID)
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(mx)
			}
			switch strings.ToLower(strings.TrimSpace(format)) {
			case "", "markdown", "md":
				fmt.Print(export.ExportMatrixMarkdown(*mx))
			case "html":
				fmt.Print(export.ExportMatrixHTML(*mx))
			default:
				return fmt.Errorf("unsupported matrix format %q (markdown|html)", format)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&format, "format", "markdown", "Output format: markdown|html")
	return cmd
}

func newSyntopicalCmd(opts *cliOptions) *cobra.Command {
	var (
		bookIDs []string
		issues  []string
		terms   []string
		scope   scopeFlags
	)
	cmd := &cobra.Command{
		Use:   "syntopical <question>",
		Short: "Build a question-triggered cross-book syntopical matrix",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir)
			if err != nil {
				return err
			}
			defer svc.Close()
			rep, err := newEngine(svc).SyntopicalMatrix(cmd.Context(), pipeline.SyntopicalOptions{
				Question: args[0],
				Issues:   issues,
				Terms:    terms,
				BookIDs:  bookIDs,
				Scope:    scope.scope(),
			})
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(rep)
			}
			fmt.Printf("Syntopical Matrix (%d issues, %d scope books)\n", len(rep.Issues), len(rep.ScopeBooks))
			for _, iss := range rep.Issues {
				for _, cell := range iss.Cells {
					fmt.Printf("- [%s x %s] %s: %s\n", cell.Issue, cell.WorkID, cell.Status, cell.Display.Label)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&bookIDs, "book", nil, "Restrict to specific book_id(s)")
	cmd.Flags().StringSliceVar(&issues, "issue", nil, "Explicit comparative issue(s)")
	cmd.Flags().StringSliceVar(&terms, "term", nil, "Comparative term seed(s)")
	scope.register(cmd)
	return cmd
}

func newImpactCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "impact [book_id]",
		Short: "Show pending cross-book alignments or the read-only impact diff for a book",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := service.Open(opts.libraryDir, service.WithSkipBleve())
			if err != nil {
				return err
			}
			defer svc.Close()
			if len(args) == 0 {
				pending, err := pipeline.ListPendingAlignments(svc.Lib)
				if err != nil {
					return err
				}
				if opts.jsonOutput {
					return printJSON(pending)
				}
				if len(pending.BookIDs) == 0 {
					fmt.Println("No pending cross-book alignments.")
					return nil
				}
				fmt.Printf("Pending alignments (%d): %s\n", len(pending.BookIDs), strings.Join(pending.BookIDs, ", "))
				return nil
			}
			rep, err := newEngine(svc).ComputeBookImpact(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if opts.jsonOutput {
				return printJSON(rep)
			}
			fmt.Printf("Impact for %s: %d affected pages, %d attribution drifts, %d gap candidates, %d counterevidence candidates\n",
				rep.BookID, len(rep.AffectedPages), len(rep.AttributionDrifts), len(rep.GapCandidates), len(rep.CounterevidenceCandidates))
			return nil
		},
	}
}

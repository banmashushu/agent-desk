package view

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"agent-desk/locales"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 59, G: 130, B: 246, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestParseYAMLFrontmatterAndHeadings(t *testing.T) {
	src := strings.Join([]string{
		"---",
		"title: \"Agent Desk Guide\"",
		"tags: [go, mygo, preview]",
		"authors:",
		"  - alice",
		"  - bob",
		"---",
		"",
		"# Welcome",
		"",
		"```md",
		"# Not A Heading Inside Fence",
		"```",
		"",
		"## Getting **Started**",
		"### Links [Docs](https://example.com)",
		"## 安装说明",
	}, "\n")

	fm, body := parseYAMLFrontmatter(src)
	if len(fm) != 3 {
		t.Fatalf("frontmatter fields = %+v, want 3", fm)
	}
	if fm[0].key != "title" || fm[0].value != "Agent Desk Guide" {
		t.Fatalf("fm[0] = %+v", fm[0])
	}
	if fm[1].key != "tags" || fm[1].value != "go, mygo, preview" {
		t.Fatalf("fm[1] = %+v", fm[1])
	}
	if fm[2].key != "authors" || fm[2].value != "alice, bob" {
		t.Fatalf("fm[2] = %+v", fm[2])
	}
	if !strings.HasPrefix(body, "# Welcome") {
		t.Fatalf("body = %q", body)
	}

	headings := extractMarkdownHeadings(body)
	if len(headings) != 4 {
		t.Fatalf("headings = %+v, want 4", headings)
	}
	if headings[0].text != "Welcome" || headings[0].slug != "welcome" || headings[0].level != 1 {
		t.Fatalf("headings[0] = %+v", headings[0])
	}
	if headings[1].text != "Getting Started" || headings[1].slug != "getting-started" || headings[1].level != 2 {
		t.Fatalf("headings[1] = %+v", headings[1])
	}
	if headings[2].text != "Links Docs" || headings[2].level != 3 {
		t.Fatalf("headings[2] = %+v", headings[2])
	}
	if headings[3].text != "安装说明" || headings[3].slug != "安装说明" || headings[3].level != 2 {
		t.Fatalf("headings[3] = %+v", headings[3])
	}

	// A document starting with a horizontal rule must not be treated as frontmatter.
	hrDoc := "---\n\n# Plain Heading\n"
	if fm2, body2 := parseYAMLFrontmatter(hrDoc); fm2 != nil || body2 != hrDoc {
		t.Fatalf("thematic break misparsed as frontmatter: fm=%+v body=%q", fm2, body2)
	}
}

func TestMarkdownFileOpensInPreviewAndSwitchesModes(t *testing.T) {
	root := t.TempDir()
	mdPath := filepath.Join(root, "README.md")
	initial := strings.Join([]string{
		"---",
		"title: Architecture Notes",
		"tags: [desktop, markdown]",
		"---",
		"",
		"# Overview",
		"",
		"Hello **rendered** preview.",
		"",
		"## Installation",
		"",
		"- [x] Build desktop app",
		"",
		"## Usage",
		"",
		"```go",
		"fmt.Println(\"hi\")",
		"```",
	}, "\n") + "\n"
	writeTestFile(t, mdPath, initial)

	m := newPreviewModel(root)
	tt := newTester(t, m)

	// Open from File Tree: clicking README.md lands directly in Markdown Preview.
	if err := tt.Click(locales.PanelTabFiles()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("tree README.md"); err != nil {
		t.Fatalf("click README.md in file tree: %v", err)
	}
	tt.Frame()

	if !m.codePreview.open || m.codePreview.kind != previewKindMarkdown || m.codePreview.mode != previewModeRendered {
		t.Fatalf("expected markdown preview open in rendered mode, got open=%v kind=%v mode=%v",
			m.codePreview.open, m.codePreview.kind, m.codePreview.mode)
	}
	if !tt.HasText("Architecture Notes") || !tt.HasText("Overview") || !tt.HasText("Installation") || !tt.HasText("Usage") {
		t.Fatalf("expected rendered frontmatter and headings in %q", tt.Texts())
	}
	if tt.HasText("# Overview") || tt.HasText("**rendered**") {
		t.Fatalf("expected rendered markdown rather than raw markers in %q", tt.Texts())
	}

	// Toggle Outline and click a heading to jump anchor.
	if err := tt.Click(locales.CodePreviewOutline()); err != nil {
		t.Fatalf("click outline toggle: %v", err)
	}
	tt.Frame()
	if !m.codePreview.mdOutlineOpen {
		t.Fatal("expected outline to open")
	}

	// Switch to Split mode and verify live preview reflects edits immediately.
	if err := tt.Click(locales.CodePreviewModeSplit()); err != nil {
		t.Fatalf("click Split mode: %v", err)
	}
	tt.Frame()
	if m.codePreview.mode != previewModeSplit {
		t.Fatalf("mode = %v, want Split", m.codePreview.mode)
	}
	// Click Edit and update buffer; live rendered preview should reflect the new heading.
	if err := tt.Click(locales.CodePreviewEdit()); err != nil {
		t.Fatalf("click Edit: %v", err)
	}
	tt.Frame()
	if !m.codePreview.editing || m.codePreview.ed.ReadOnly {
		t.Fatal("expected editor editable after clicking Edit")
	}
	edited := initial + "\n## Live Updated Section\n"
	m.codePreview.buf.Set(edited)
	tt.Frame()
	if !tt.HasText("Live Updated Section") {
		t.Fatalf("live split preview did not reflect edit in %q", tt.Texts())
	}

	// Close with Escape -> draft kept -> reopening restores draft into Split edit mode.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if m.codePreview.open {
		t.Fatal("expected modal closed after Escape")
	}
	tt.Frame()
	m.OpenCodePreview("s1", root, "README.md")
	tt.Frame()
	if m.codePreview.mode != previewModeSplit || !m.codePreview.editing || !m.codePreview.buf.Modified() {
		t.Fatalf("restored markdown draft should reopen in editable split mode, got mode=%v editing=%v mod=%v",
			m.codePreview.mode, m.codePreview.editing, m.codePreview.buf.Modified())
	}

	// Save via Cmd+S persists changes and clears modified flag.
	tt.Key(ui.Super, ui.KeyS)
	tt.Frame()
	if got := readTestFile(t, mdPath); got != edited {
		t.Fatalf("disk after Cmd+S = %q, want %q", got, edited)
	}
	if m.codePreview.buf.Modified() {
		t.Fatal("buffer still modified after Cmd+S")
	}

	// Switch to Source mode.
	if err := tt.Click(locales.CodePreviewModeSource()); err != nil {
		t.Fatalf("click Source mode: %v", err)
	}
	tt.Frame()
	if m.codePreview.mode != previewModeSource {
		t.Fatalf("mode = %v, want Source", m.codePreview.mode)
	}

	// OpenCodePreviewAtLine jumps to Source mode at the target line while keeping Preview toggle.
	m.OpenCodePreviewAtLine("s1", root, "README.md", 6)
	tt.Frame()
	if m.codePreview.mode != previewModeSource {
		t.Fatalf("OpenCodePreviewAtLine should open in Source mode, got %v", m.codePreview.mode)
	}
	if !tt.HasText(locales.CodePreviewModePreview()) {
		t.Fatalf("expected Preview switch available after OpenCodePreviewAtLine")
	}
}

func TestMarkdownRelativeLinksNavigationAndImageSecurity(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	docsDir := filepath.Join(root, "docs")
	if err := os.MkdirAll(docsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(docsDir, "guide.md"), "# Guide\n\nSee [API](./api.md#endpoints) and [Main](../main.go#L2).\n")
	writeTestFile(t, filepath.Join(docsDir, "api.md"), "# API\n\n## Endpoints\n\nGET /health\n")
	writeTestFile(t, filepath.Join(root, "main.go"), "package main\nfunc main() {}\n")
	if err := os.WriteFile(filepath.Join(docsDir, "pic.png"), makeTestPNG(t, 20, 16), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(docsDir, "icon.svg"), `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24"><rect width="24" height="24"/></svg>`)

	secretPNG := filepath.Join(outside, "secret.png")
	if err := os.WriteFile(secretPNG, makeTestPNG(t, 12, 12), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretPNG, filepath.Join(docsDir, "leak.png")); err != nil {
		t.Fatal(err)
	}

	// Test local workspace image loader & symlink/remote rejection.
	loader := markdownWorkspaceImageLoader(root, "docs/guide.md")
	if src, err := loader("./pic.png"); err != nil || src == nil {
		t.Fatalf("expected relative PNG to load, got src=%v err=%v", src, err)
	}
	if src, err := loader("icon.svg"); err != nil || src == nil {
		t.Fatalf("expected relative SVG to load, got src=%v err=%v", src, err)
	}
	if src, err := loader("./leak.png"); err == nil || src != nil {
		t.Fatalf("expected symlinked image outside workspace to be rejected, got src=%v err=%v", src, err)
	}
	if src, err := loader("../../outside/secret.png"); err == nil || src != nil {
		t.Fatalf("expected traversal image to be rejected, got src=%v err=%v", src, err)
	}
	if src, err := loader("https://example.com/pixel.png"); err == nil || src != nil {
		t.Fatalf("expected remote image URL to be skipped, got src=%v err=%v", src, err)
	}

	m := newPreviewModel(root)
	tt := newTester(t, m)
	m.OpenCodePreview("s1", root, "docs/guide.md")
	tt.Frame()

	// Same-doc heading anchor updates anchor & version.
	m.handlePreviewMarkdownLink("#install", false)
	if m.codePreview.mdAnchor != "install" || m.codePreview.mdAnchorVer == 0 {
		t.Fatalf("anchor = %q ver = %d", m.codePreview.mdAnchor, m.codePreview.mdAnchorVer)
	}

	// Relative link to another markdown file with anchor navigates and pushes Back history.
	m.handlePreviewMarkdownLink("./api.md#endpoints", false)
	tt.Frame()
	if m.codePreview.relPath != "docs/api.md" || m.codePreview.mode != previewModeRendered || m.codePreview.mdAnchor != "endpoints" {
		t.Fatalf("after relative md link: rel=%q mode=%v anchor=%q", m.codePreview.relPath, m.codePreview.mode, m.codePreview.mdAnchor)
	}
	if len(m.codePreview.navBack) != 1 || m.codePreview.navBack[0].relPath != "docs/guide.md" {
		t.Fatalf("navBack = %+v", m.codePreview.navBack)
	}

	// Back & Forward toolbar navigation buttons work.
	if err := tt.Click(locales.CodePreviewBack()); err != nil {
		t.Fatalf("click Back: %v", err)
	}
	tt.Frame()
	if m.codePreview.relPath != "docs/guide.md" {
		t.Fatalf("after Back: rel=%q", m.codePreview.relPath)
	}
	if err := tt.Click(locales.CodePreviewForward()); err != nil {
		t.Fatalf("click Forward: %v", err)
	}
	tt.Frame()
	if m.codePreview.relPath != "docs/api.md" {
		t.Fatalf("after Forward: rel=%q", m.codePreview.relPath)
	}

	// Relative link to Go file with line opens in Source mode at that line.
	m.handlePreviewMarkdownLink("../main.go#L2", false)
	tt.Frame()
	if m.codePreview.relPath != "main.go" || m.codePreview.mode != previewModeSource {
		t.Fatalf("after code link: rel=%q mode=%v", m.codePreview.relPath, m.codePreview.mode)
	}

	// Chat link with Markdown heading anchor opens in Preview mode at that anchor.
	sess, _ := m.Selected()
	m.HandleMarkdownLink(sess, "docs/api.md#endpoints", false)
	tt.Frame()
	if m.codePreview.relPath != "docs/api.md" || m.codePreview.mode != previewModeRendered || m.codePreview.mdAnchor != "endpoints" {
		t.Fatalf("chat anchor link: rel=%q mode=%v anchor=%q", m.codePreview.relPath, m.codePreview.mode, m.codePreview.mdAnchor)
	}
}

func TestSVGPreviewLiveEditAndInvalidMarkup(t *testing.T) {
	root := t.TempDir()
	svgPath := filepath.Join(root, "logo.svg")
	validSVG := `<svg xmlns="http://www.w3.org/2000/svg" width="32" height="32" viewBox="0 0 32 32"><circle cx="16" cy="16" r="12" fill="#3b82f6"/></svg>`
	writeTestFile(t, svgPath, validSVG)

	m := newPreviewModel(root)
	m.OpenCodePreview("s1", root, "logo.svg")
	tt := newTester(t, m)
	tt.Frame()

	if m.codePreview.kind != previewKindSVG || m.codePreview.mode != previewModeRendered {
		t.Fatalf("svg kind=%v mode=%v", m.codePreview.kind, m.codePreview.mode)
	}
	if !tt.HasText("SVG") || !tt.HasText("32 × 32 px") {
		t.Fatalf("missing SVG metadata in %q", tt.Texts())
	}

	// Exercise zoom and background switcher buttons.
	if err := tt.Click(locales.CodePreviewZoomIn()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.codePreview.visualZoom <= 0 {
		t.Fatalf("expected explicit zoom after ZoomIn, got %v", m.codePreview.visualZoom)
	}
	if err := tt.Click(locales.CodePreviewBgDark()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.codePreview.visualBg != previewBgDark {
		t.Fatalf("visualBg = %v, want Dark", m.codePreview.visualBg)
	}

	// Switch to Split and enter malformed XML: should render parse error notice cleanly.
	if err := tt.Click(locales.CodePreviewModeSplit()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	m.codePreview.buf.Set("<svg><unclosed")
	tt.Frame()
	if !tt.HasText(locales.CodePreviewSVGParseFailed()) {
		t.Fatalf("expected SVG parse failure notice in %q", tt.Texts())
	}

	// Restore valid SVG and verify recovery.
	m.codePreview.buf.Set(validSVG)
	tt.Frame()
	if tt.HasText(locales.CodePreviewSVGParseFailed()) || !tt.HasText("32 × 32 px") {
		t.Fatalf("SVG preview did not recover after fixing markup: %q", tt.Texts())
	}
}

func TestRasterImageFilePreviewAndSecurity(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	assetsDir := filepath.Join(root, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "banner.png"), makeTestPNG(t, 48, 24), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "broken.png"), "not actually a png")
	secretPNG := filepath.Join(outside, "secret.png")
	if err := os.WriteFile(secretPNG, makeTestPNG(t, 16, 16), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretPNG, filepath.Join(root, "leak.png")); err != nil {
		t.Fatal(err)
	}

	m := newPreviewModel(root)
	tt := newTester(t, m)

	// Valid PNG opens in visual preview (not rejected as binary).
	m.OpenCodePreview("s1", root, "assets/banner.png")
	tt.Frame()
	if m.codePreview.problem != "" || m.codePreview.kind != previewKindImage || m.codePreview.mode != previewModeRendered {
		t.Fatalf("banner.png: problem=%q kind=%v mode=%v", m.codePreview.problem, m.codePreview.kind, m.codePreview.mode)
	}
	if m.codePreview.imgW != 48 || m.codePreview.imgH != 24 || m.codePreview.imgFormat != "PNG" {
		t.Fatalf("banner.png dims = %vx%v format=%q", m.codePreview.imgW, m.codePreview.imgH, m.codePreview.imgFormat)
	}
	if !tt.HasText("PNG") || !tt.HasText("48 × 24 px") {
		t.Fatalf("missing image metadata in %q", tt.Texts())
	}

	// Corrupt image file produces a clear decode error.
	m.OpenCodePreview("s1", root, "broken.png")
	tt.Frame()
	if m.codePreview.problem != locales.CodePreviewImageFailed() {
		t.Fatalf("broken.png problem = %q, want %q", m.codePreview.problem, locales.CodePreviewImageFailed())
	}

	// Symlinked image outside workspace is refused.
	m.OpenCodePreview("s1", root, "leak.png")
	if m.codePreview.problem != locales.CodePreviewFailed() || m.codePreview.imgSrc != nil {
		t.Fatalf("leak.png: problem=%q imgSrc=%v", m.codePreview.problem, m.codePreview.imgSrc)
	}
}

func TestCSVAndTSVTablePreviewFilterSortAndSource(t *testing.T) {
	root := t.TempDir()
	csvContent := "\uFEFFName,Score,Note\nAlpha,10,\"hello, world\"\nBeta,2,second\nGamma,100\n"
	writeTestFile(t, filepath.Join(root, "metrics.csv"), csvContent)
	writeTestFile(t, filepath.Join(root, "data.tsv"), "Key\tValue\nfoo\tbar\n")

	m := newPreviewModel(root)
	tt := newTester(t, m)

	m.OpenCodePreview("s1", root, "metrics.csv")
	tt.Frame()
	if m.codePreview.kind != previewKindCSV || m.codePreview.mode != previewModeRendered {
		t.Fatalf("csv kind=%v mode=%v", m.codePreview.kind, m.codePreview.mode)
	}
	if !tt.HasText("CSV") || !tt.HasText(locales.CodePreviewTableRows("3", "3")) {
		t.Fatalf("missing CSV header/count in %q", tt.Texts())
	}
	if !tt.HasText("hello, world") || !tt.HasText("Gamma") {
		t.Fatalf("missing parsed CSV cells in %q", tt.Texts())
	}

	// Filter rows case-insensitively.
	m.codePreview.csvFilter = "beta"
	tt.Frame()
	if !tt.HasText(locales.CodePreviewTableFiltered("1", "3", "3")) {
		t.Fatalf("missing filtered row count in %q", tt.Texts())
	}

	// Numeric-aware sorting puts 2 before 10 before 100.
	m.codePreview.csvFilter = ""
	m.codePreview.csvSort = ui.SortOrder{Column: "col-1", Descending: false}
	viewIdx := m.codePreview.ensureCSVViewRows(m.codePreview.csvRows)
	if len(viewIdx) != 3 || m.codePreview.csvRows[viewIdx[0]][0] != "Beta" || m.codePreview.csvRows[viewIdx[2]][0] != "Gamma" {
		t.Fatalf("numeric sort order unexpected: idx=%v rows=%v", viewIdx, m.codePreview.csvRows)
	}

	// Switch to Source mode, add a row, switch back to Preview -> sees 4 rows.
	if err := tt.Click(locales.CodePreviewModeSource()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.codePreview.mode != previewModeSource {
		t.Fatalf("mode = %v, want Source", m.codePreview.mode)
	}
	m.codePreview.buf.Set(csvContent + "Delta,50,fourth\n")
	if err := tt.Click(locales.CodePreviewModePreview()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(locales.CodePreviewTableRows("4", "3")) || !tt.HasText("Delta") {
		t.Fatalf("updated CSV table did not show new row in %q", tt.Texts())
	}

	// TSV opens with tab delimiter.
	m.OpenCodePreview("s1", root, "data.tsv")
	tt.Frame()
	if !tt.HasText("TSV") || !tt.HasText("foo") || !tt.HasText("bar") {
		t.Fatalf("TSV preview missing cells in %q", tt.Texts())
	}
}

func TestSkillsAndRulesModalMarkdownPreviewToggle(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	skillDir := filepath.Join(proj, ".agents", "skills", "demo-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(skillDir, "SKILL.md"), "---\nname: demo-skill\ndescription: Demo\n---\n\n# Demo Heading\n\nFollow **these** steps.\n")
	writeTestFile(t, filepath.Join(proj, "AGENTS.md"), "# Repo Rules\n\nAlways run **tests**.\n")

	m := newPreviewModel(proj)
	m.home = home
	tt := newTester(t, m)

	// Skills Hub opens SKILL.md in rendered Preview mode by default and switches to Source.
	m.OpenSkillsHub()
	tt.Frame()
	if m.skillsDlg.viewMode != 0 || !tt.HasText("Demo Heading") || tt.HasText("# Demo Heading") {
		t.Fatalf("skills modal should preview rendered SKILL.md, viewMode=%d texts=%q", m.skillsDlg.viewMode, tt.Texts())
	}
	if err := tt.Click(locales.CodePreviewModeSource()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.skillsDlg.viewMode != 1 {
		t.Fatalf("skills viewMode = %d, want 1", m.skillsDlg.viewMode)
	}
	m.skillsDlg.open = false
	tt.Frame()

	// Project Rules opens existing AGENTS.md in rendered Preview mode and switches to Source.
	m.openProjectRules(proj)
	tt.Frame()
	if m.rulesDlg.viewMode != 0 || !tt.HasText("Repo Rules") || tt.HasText("# Repo Rules") {
		t.Fatalf("rules modal should preview rendered AGENTS.md, viewMode=%d texts=%q", m.rulesDlg.viewMode, tt.Texts())
	}
	if err := tt.Click(locales.CodePreviewModeSource()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.rulesDlg.viewMode != 1 {
		t.Fatalf("rules viewMode = %d, want 1", m.rulesDlg.viewMode)
	}
}

func TestMarkdownPreviewScrollsLongDocument(t *testing.T) {
	root := t.TempDir()
	var b strings.Builder
	b.WriteString("# Long Document Top\n\n")
	for i := 1; i <= 40; i++ {
		b.WriteString("## Section ")
		b.WriteString(strings.Repeat("Title ", 2))
		b.WriteByte(byte('0' + (i / 10)))
		b.WriteByte(byte('0' + (i % 10)))
		b.WriteString("\n\nParagraph text line one with enough detail to occupy real vertical space in the document preview viewport.\n\n")
	}
	b.WriteString("## Final Bottom Section\n\nReached the very end of the file.\n")
	writeTestFile(t, filepath.Join(root, "LONG.md"), b.String())

	m := newPreviewModel(root)
	m.OpenCodePreview("s1", root, "LONG.md")
	tt := newTester(t, m)
	tt.Frame()

	// 1. Rendered Preview mode must constrain scroll viewport height (MaxY > 0) and respond to vertical scroll.
	if m.codePreview.mdScroll.MaxY <= 0 {
		t.Fatalf("rendered preview is not scrollable: MaxY=%v Y=%v", m.codePreview.mdScroll.MaxY, m.codePreview.mdScroll.Y)
	}
	r, ok := tt.Find("Long Document Top")
	if !ok {
		t.Fatalf("top heading not found on initial render; texts=%q", tt.Texts())
	}
	// Top heading should be near the top of the preview pane, not vertically centered/clipped off!
	if r.Y < 0 {
		t.Fatalf("top heading clipped above viewport: rect=%+v", r)
	}
	tt.Scroll(r.X+20, r.Y+80, 0, 300)
	tt.Frame()
	if m.codePreview.mdScroll.Y <= 0 {
		t.Fatalf("vertical scroll down did not advance mdScroll.Y: Y=%v MaxY=%v", m.codePreview.mdScroll.Y, m.codePreview.mdScroll.MaxY)
	}
	afterDown := m.codePreview.mdScroll.Y
	// Scroll all the way to the bottom and verify scrolling back up also works.
	tt.Scroll(r.X+20, r.Y+80, 0, 10000)
	tt.Frame()
	if m.codePreview.mdScroll.Y <= afterDown {
		t.Fatalf("scrolling to bottom did not reach further down: Y=%v afterDown=%v MaxY=%v", m.codePreview.mdScroll.Y, afterDown, m.codePreview.mdScroll.MaxY)
	}
	tt.Scroll(r.X+20, r.Y+80, 0, -400)
	tt.Frame()
	if m.codePreview.mdScroll.Y >= m.codePreview.mdScroll.MaxY {
		t.Fatalf("vertical scroll up did not reduce mdScroll.Y: Y=%v MaxY=%v", m.codePreview.mdScroll.Y, m.codePreview.mdScroll.MaxY)
	}

	// 2. Outline open: both main preview and outline sidebar remain scrollable.
	if err := tt.Click(locales.CodePreviewOutline()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.codePreview.mdScroll.MaxY <= 0 {
		t.Fatalf("preview not scrollable with outline open: MaxY=%v", m.codePreview.mdScroll.MaxY)
	}
	if m.codePreview.mdOutlineScroll.MaxY <= 0 {
		t.Fatalf("outline not scrollable for 40 headings: MaxY=%v", m.codePreview.mdOutlineScroll.MaxY)
	}

	// 3. Split mode: right-hand Markdown preview pane must also scroll cleanly.
	if err := tt.Click(locales.CodePreviewModeSplit()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.codePreview.mdScroll.MaxY <= 0 {
		t.Fatalf("split preview is not scrollable: MaxY=%v", m.codePreview.mdScroll.MaxY)
	}
	splitPrevY := m.codePreview.mdScroll.Y
	// Scroll over the right half of the split modal.
	tt.Scroll(900, 420, 0, -200)
	tt.Frame()
	if m.codePreview.mdScroll.Y == splitPrevY {
		t.Fatalf("split preview did not respond to scroll: Y=%v MaxY=%v", m.codePreview.mdScroll.Y, m.codePreview.mdScroll.MaxY)
	}

	// 4. Zoomed raster image scrolls cleanly in visual preview.
	if err := os.WriteFile(filepath.Join(root, "big.png"), makeTestPNG(t, 600, 600), 0o644); err != nil {
		t.Fatal(err)
	}
	m.OpenCodePreview("s1", root, "big.png")
	m.codePreview.visualZoom = 3.0
	tt.Frame()
	if m.codePreview.visualScroll.MaxX <= 0 || m.codePreview.visualScroll.MaxY <= 0 {
		t.Fatalf("zoomed image should be scrollable both ways: MaxX=%v MaxY=%v",
			m.codePreview.visualScroll.MaxX, m.codePreview.visualScroll.MaxY)
	}
	m.codePreview.open = false
	tt.Frame()

	// 5. Long SKILL.md and AGENTS.md previews also scroll inside Skills Hub and Rules modal.
	skillDir := filepath.Join(root, ".agents", "skills", "long-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(skillDir, "SKILL.md"), b.String())
	writeTestFile(t, filepath.Join(root, "AGENTS.md"), b.String())
	m.home = t.TempDir()
	m.OpenSkillsHub()
	tt.Frame()
	if m.skillsDlg.mdScroll.MaxY <= 0 {
		t.Fatalf("skills modal markdown preview not scrollable: MaxY=%v", m.skillsDlg.mdScroll.MaxY)
	}
	m.skillsDlg.open = false
	tt.Frame()

	m.openProjectRules(root)
	tt.Frame()
	if m.rulesDlg.mdScroll.MaxY <= 0 {
		t.Fatalf("rules modal markdown preview not scrollable: MaxY=%v", m.rulesDlg.mdScroll.MaxY)
	}
}


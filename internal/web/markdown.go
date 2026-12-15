package web

import (
	"bytes"
	"html/template"
	"regexp"
	"strconv"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const (
	underlineOpenTag      = "<u>"
	underlineCloseTag     = "</u>"
	underlineParserPrio   = 350 // Higher than RawHTMLParser (400), lower than CodeSpanParser (100).
	underlineRendererPrio = 500
	imageSizePrio         = 500
	minImageDisplayWidth  = 40
	maxImageDisplayWidth  = 2400
)

// MarkdownRenderer converts GitHub-Flavored Markdown into sanitized HTML.
type MarkdownRenderer struct {
	engine    goldmark.Markdown
	sanitizer *bluemonday.Policy
}

func NewMarkdownRenderer() *MarkdownRenderer {
	engine := goldmark.New(
		goldmark.WithExtensions(extension.GFM, newUnderlineExtension(), newImageSizeExtension()),
		goldmark.WithRendererOptions(gmhtml.WithHardWraps()),
	)

	policy := bluemonday.UGCPolicy()
	// Allow inline underline tags produced by underlineExtension.
	policy.AllowElements("u")
	// Allow safe integer display width on images (e.g. ![imagem|420](/_api/images/...)).
	policy.AllowAttrs("width").Matching(regexp.MustCompile(`^[0-9]{2,4}$`)).OnElements("img")
	// Allow GFM task list checkboxes (<input type="checkbox" disabled checked>).
	policy.AllowAttrs("type").Matching(regexp.MustCompile(`^checkbox$`)).OnElements("input")
	policy.AllowAttrs("checked", "disabled").OnElements("input")
	// Preserve fenced code block language classes.
	policy.AllowAttrs("class").Matching(regexp.MustCompile(`^language-[a-zA-Z0-9_+-]+$`)).OnElements("code")
	// External links open in a new tab with rel="noopener noreferrer";
	// relative internal note links stay in the same tab.
	policy.AddTargetBlankToFullyQualifiedLinks(true)

	return &MarkdownRenderer{
		engine:    engine,
		sanitizer: policy,
	}
}

// Render converts Markdown (GFM) into sanitized HTML safe for rendering.
func (r *MarkdownRenderer) Render(source string) (template.HTML, error) {
	if strings.TrimSpace(source) == "" {
		return "", nil
	}
	var buf bytes.Buffer
	if err := r.engine.Convert([]byte(source), &buf); err != nil {
		return "", err
	}
	safe := r.sanitizer.SanitizeBytes(buf.Bytes())
	return template.HTML(safe), nil
}

var kindUnderline = ast.NewNodeKind("Underline")

type underlineNode struct {
	ast.BaseInline
}

func (n *underlineNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, nil, nil)
}

func (n *underlineNode) Kind() ast.NodeKind {
	return kindUnderline
}

type underlineDelimiterProcessor struct{}

func (p *underlineDelimiterProcessor) IsDelimiter(b byte) bool {
	return b == '<'
}

func (p *underlineDelimiterProcessor) CanOpenCloser(opener, closer *parser.Delimiter) bool {
	return opener.Processor == p && closer.Processor == p && opener.CanOpen && closer.CanClose
}

func (p *underlineDelimiterProcessor) OnMatch(_ int) ast.Node {
	return &underlineNode{}
}

type underlineParser struct {
	processor *underlineDelimiterProcessor
}

func (p *underlineParser) Trigger() []byte {
	return []byte{'<'}
}

func (p *underlineParser) Parse(_ ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, segment := block.PeekLine()
	if hasTagPrefix(line, underlineOpenTag) {
		node := parser.NewDelimiter(true, false, 1, '<', p.processor)
		node.Segment = segment.WithStop(segment.Start + len(underlineOpenTag))
		block.Advance(len(underlineOpenTag))
		pc.PushDelimiter(node)
		return node
	}
	if hasTagPrefix(line, underlineCloseTag) {
		node := parser.NewDelimiter(false, true, 1, '<', p.processor)
		node.Segment = segment.WithStop(segment.Start + len(underlineCloseTag))
		block.Advance(len(underlineCloseTag))
		pc.PushDelimiter(node)
		return node
	}
	return nil
}

func hasTagPrefix(line []byte, tag string) bool {
	return len(line) >= len(tag) && strings.EqualFold(string(line[:len(tag)]), tag)
}

type underlineHTMLRenderer struct{}

func (r *underlineHTMLRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(kindUnderline, r.renderUnderline)
}

func (r *underlineHTMLRenderer) renderUnderline(
	w util.BufWriter, _ []byte, _ ast.Node, entering bool,
) (ast.WalkStatus, error) {
	tag := underlineCloseTag
	if entering {
		tag = underlineOpenTag
	}
	if _, err := w.WriteString(tag); err != nil {
		return ast.WalkStop, err
	}
	return ast.WalkContinue, nil
}

type underlineExtension struct{}

func newUnderlineExtension() goldmark.Extender {
	return &underlineExtension{}
}

func (e *underlineExtension) Extend(m goldmark.Markdown) {
	processor := &underlineDelimiterProcessor{}
	m.Parser().AddOptions(parser.WithInlineParsers(
		util.Prioritized(&underlineParser{processor: processor}, underlineParserPrio),
	))
	m.Renderer().AddOptions(renderer.WithNodeRenderers(
		util.Prioritized(&underlineHTMLRenderer{}, underlineRendererPrio),
	))
}

type imageSizeTransformer struct{}

func (t *imageSizeTransformer) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	source := reader.Source()
	// Callback never returns an error.
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		imgNode, ok := node.(*ast.Image)
		if !ok {
			return ast.WalkContinue, nil
		}
		applyTrailingImageWidth(imgNode, source)
		return ast.WalkContinue, nil
	})
}

func applyTrailingImageWidth(imgNode *ast.Image, source []byte) {
	lastText, ok := imgNode.LastChild().(*ast.Text)
	if !ok {
		return
	}
	raw := string(lastText.Segment.Value(source))
	trimmedLen, width, ok := parseTrailingImageWidth(raw)
	if !ok {
		return
	}
	lastText.Segment = lastText.Segment.WithStop(lastText.Segment.Start + trimmedLen)
	imgNode.SetAttributeString("width", strconv.Itoa(width))
}

func parseTrailingImageWidth(raw string) (int, int, bool) {
	pipeIdx := strings.LastIndexByte(raw, '|')
	if pipeIdx < 0 || pipeIdx == len(raw)-1 {
		return 0, 0, false
	}
	digits := raw[pipeIdx+1:]
	if !isAllASCIIDigits(digits) {
		return 0, 0, false
	}
	width, err := strconv.Atoi(digits)
	if err != nil || width < minImageDisplayWidth || width > maxImageDisplayWidth {
		return 0, 0, false
	}
	return pipeIdx, width, true
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

type imageSizeExtension struct{}

func newImageSizeExtension() goldmark.Extender {
	return &imageSizeExtension{}
}

func (e *imageSizeExtension) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(parser.WithASTTransformers(
		util.Prioritized(&imageSizeTransformer{}, imageSizePrio),
	))
}

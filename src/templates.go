package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"
	"text/template/parse"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const (
	maxTemplateFileBytes = 256 * 1024
	maxSubjectChars      = 200
	maxFromNameChars     = 100
	maxTextChars         = 10000
)

var (
	templateNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	variableNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	localeTagPattern    = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
)

var reservedTemplateVars = map[string]struct{}{
	"code":               {},
	"expires_in_minutes": {},
	"expires_at":         {},
	"service":            {},
}

type rawTemplateFile struct {
	Service       string                    `yaml:"service"`
	DefaultLocale string                    `yaml:"default_locale"`
	Templates     map[string]rawTemplateDef `yaml:"templates"`
}

type rawTemplateDef struct {
	Variables []string                       `yaml:"variables"`
	Email     map[string]rawEmailLocaleEntry `yaml:"email"`
}

type rawEmailLocaleEntry struct {
	FromName string `yaml:"from_name"`
	Subject  string `yaml:"subject"`
	Text     string `yaml:"text"`
}

type compiledEmailLocale struct {
	fromName *template.Template
	subject  *template.Template
	text     *template.Template
}

type compiledTemplate struct {
	variables map[string]struct{}
	locales   map[string]compiledEmailLocale
}

type serviceTemplates struct {
	service       string
	defaultLocale string
	templates     map[string]compiledTemplate
}

type templateCatalog struct {
	services map[string]serviceTemplates
}

type templateStats struct {
	Services  int
	Templates int
	Locales   int
}

func (c *templateCatalog) stats() templateStats {
	if c == nil {
		return templateStats{}
	}
	var st templateStats
	st.Services = len(c.services)
	for _, svc := range c.services {
		st.Templates += len(svc.templates)
		for _, tmpl := range svc.templates {
			st.Locales += len(tmpl.locales)
		}
	}
	return st
}

func (c *templateCatalog) resolve(service, tmplName, locale string) (*compiledTemplate, string, compiledEmailLocale, error) {
	if c == nil {
		return nil, "", compiledEmailLocale{}, ErrTemplateNotFound
	}
	svc, ok := c.services[service]
	if !ok {
		return nil, "", compiledEmailLocale{}, ErrTemplateNotFound
	}
	tmpl, ok := svc.templates[tmplName]
	if !ok {
		return nil, "", compiledEmailLocale{}, ErrTemplateNotFound
	}

	chosenLocale := locale
	if chosenLocale != "" {
		if entry, ok := tmpl.locales[chosenLocale]; ok {
			return &tmpl, chosenLocale, entry, nil
		}
	}
	if svc.defaultLocale != "" {
		if entry, ok := tmpl.locales[svc.defaultLocale]; ok {
			return &tmpl, svc.defaultLocale, entry, nil
		}
	}
	return nil, "", compiledEmailLocale{}, ErrLocaleNotAvailable
}

func (t *compiledTemplate) render(entry compiledEmailLocale, data map[string]string) (fromName, subject, text string, err error) {
	fromName, err = executeTextTemplate(entry.fromName, data)
	if err != nil {
		return "", "", "", fmt.Errorf("render from_name: %w", err)
	}
	subject, err = executeTextTemplate(entry.subject, data)
	if err != nil {
		return "", "", "", fmt.Errorf("render subject: %w", err)
	}
	text, err = executeTextTemplate(entry.text, data)
	if err != nil {
		return "", "", "", fmt.Errorf("render text: %w", err)
	}
	if hasControlChar(fromName) || utf8.RuneCountInString(fromName) > maxFromNameChars {
		return "", "", "", errors.New("rendered from_name exceeds limits or contains control characters")
	}
	if hasControlChar(subject) || subject == "" || utf8.RuneCountInString(subject) > maxSubjectChars {
		return "", "", "", errors.New("rendered subject exceeds limits or contains control characters")
	}
	if utf8.RuneCountInString(text) > maxTextChars {
		return "", "", "", errors.New("rendered text exceeds character limit")
	}
	return fromName, subject, text, nil
}

func executeTextTemplate(t *template.Template, data map[string]string) (string, error) {
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func loadTemplatesDir(dir string) (*templateCatalog, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, nil
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("templates directory %q: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("templates path %q is not a directory", dir)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read templates directory %q: %w", dir, err)
	}

	catalog := &templateCatalog{services: make(map[string]serviceTemplates)}
	seenFiles := make(map[string]string)

	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
			continue
		}

		path := filepath.Join(dir, name)
		linfo, err := os.Lstat(path)
		if err != nil {
			return nil, fmt.Errorf("%s: stat failed: %w", path, err)
		}
		if !linfo.Mode().IsRegular() {
			return nil, fmt.Errorf("%s: must be a regular file", path)
		}
		if linfo.Size() > maxTemplateFileBytes {
			return nil, fmt.Errorf("%s: file exceeds maximum size of %d bytes", path, maxTemplateFileBytes)
		}

		base := strings.TrimSuffix(strings.TrimSuffix(name, ".yaml"), ".yml")
		if !serviceNamePattern.MatchString(base) {
			return nil, fmt.Errorf("%s: file base name %q is not a valid service slug", path, base)
		}
		if prev, dup := seenFiles[base]; dup {
			return nil, fmt.Errorf("%s: duplicate template file for service %q (already loaded %s)", path, base, prev)
		}
		seenFiles[base] = path

		svc, err := loadTemplateFile(path, base)
		if err != nil {
			return nil, err
		}
		catalog.services[svc.service] = svc
	}

	return catalog, nil
}

func loadTemplateFile(path, expectedService string) (serviceTemplates, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return serviceTemplates{}, fmt.Errorf("%s: read failed: %w", path, err)
	}

	var raw rawTemplateFile
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil {
		return serviceTemplates{}, fmt.Errorf("%s: invalid YAML: %w", path, err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return serviceTemplates{}, fmt.Errorf("%s: unexpected extra YAML document", path)
	}

	if raw.Service != expectedService {
		return serviceTemplates{}, fmt.Errorf("%s: service %q does not match file name %q", path, raw.Service, expectedService)
	}
	if raw.DefaultLocale != "" && !localeTagPattern.MatchString(raw.DefaultLocale) {
		return serviceTemplates{}, fmt.Errorf("%s: invalid default_locale %q", path, raw.DefaultLocale)
	}
	if len(raw.Templates) == 0 {
		return serviceTemplates{}, fmt.Errorf("%s: templates map must not be empty", path)
	}

	compiled := serviceTemplates{
		service:       raw.Service,
		defaultLocale: raw.DefaultLocale,
		templates:     make(map[string]compiledTemplate, len(raw.Templates)),
	}

	for tmplName, tmplDef := range raw.Templates {
		if !templateNamePattern.MatchString(tmplName) {
			return serviceTemplates{}, fmt.Errorf("%s: invalid template name %q", path, tmplName)
		}

		declared := make(map[string]struct{}, len(tmplDef.Variables))
		for _, v := range tmplDef.Variables {
			if !variableNamePattern.MatchString(v) {
				return serviceTemplates{}, fmt.Errorf("%s: template %q has invalid variable name %q", path, tmplName, v)
			}
			if _, isReserved := reservedTemplateVars[v]; isReserved {
				return serviceTemplates{}, fmt.Errorf("%s: template %q cannot declare reserved variable %q", path, tmplName, v)
			}
			if _, dup := declared[v]; dup {
				return serviceTemplates{}, fmt.Errorf("%s: template %q has duplicate variable %q", path, tmplName, v)
			}
			declared[v] = struct{}{}
		}

		if len(tmplDef.Email) == 0 {
			return serviceTemplates{}, fmt.Errorf("%s: template %q must define at least one email locale", path, tmplName)
		}
		if raw.DefaultLocale != "" {
			if _, ok := tmplDef.Email[raw.DefaultLocale]; !ok {
				return serviceTemplates{}, fmt.Errorf("%s: template %q is missing default_locale %q", path, tmplName, raw.DefaultLocale)
			}
		}

		allowed := make(map[string]struct{}, len(declared)+len(reservedTemplateVars))
		for k := range reservedTemplateVars {
			allowed[k] = struct{}{}
		}
		for k := range declared {
			allowed[k] = struct{}{}
		}

		dummy := map[string]string{
			"code":               "000000",
			"expires_in_minutes": "5",
			"expires_at":         "2026-01-01T00:00:00Z",
			"service":            raw.Service,
		}
		for v := range declared {
			dummy[v] = "x"
		}

		locales := make(map[string]compiledEmailLocale, len(tmplDef.Email))
		for locale, entry := range tmplDef.Email {
			if !localeTagPattern.MatchString(locale) {
				return serviceTemplates{}, fmt.Errorf("%s: template %q has invalid locale %q", path, tmplName, locale)
			}

			fromTmpl, err := parseAndCheckTemplate(path, tmplName, locale, "from_name", entry.FromName, allowed)
			if err != nil {
				return serviceTemplates{}, err
			}
			subjTmpl, err := parseAndCheckTemplate(path, tmplName, locale, "subject", entry.Subject, allowed)
			if err != nil {
				return serviceTemplates{}, err
			}
			textTmpl, err := parseAndCheckTemplate(path, tmplName, locale, "text", entry.Text, allowed)
			if err != nil {
				return serviceTemplates{}, err
			}

			if !treeReferencesField(textTmpl.Tree.Root, "code") {
				return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q text must reference {{.code}}", path, tmplName, locale)
			}

			renderedFrom, err := executeTextTemplate(fromTmpl, dummy)
			if err != nil {
				return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q from_name render failed: %w", path, tmplName, locale, err)
			}
			if hasControlChar(renderedFrom) || utf8.RuneCountInString(renderedFrom) > maxFromNameChars {
				return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q from_name must be single-line, <= %d chars, without control characters", path, tmplName, locale, maxFromNameChars)
			}

			renderedSubj, err := executeTextTemplate(subjTmpl, dummy)
			if err != nil {
				return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q subject render failed: %w", path, tmplName, locale, err)
			}
			if renderedSubj == "" || hasControlChar(renderedSubj) || utf8.RuneCountInString(renderedSubj) > maxSubjectChars {
				return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q subject must be non-empty, single-line, <= %d chars, without control characters", path, tmplName, locale, maxSubjectChars)
			}

			renderedText, err := executeTextTemplate(textTmpl, dummy)
			if err != nil {
				return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q text render failed: %w", path, tmplName, locale, err)
			}
			if utf8.RuneCountInString(renderedText) > maxTextChars {
				return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q text exceeds %d chars", path, tmplName, locale, maxTextChars)
			}
			if !strings.Contains(renderedText, "000000") {
				return serviceTemplates{}, fmt.Errorf("%s: template %q locale %q text must output the code when rendered", path, tmplName, locale)
			}

			locales[locale] = compiledEmailLocale{
				fromName: fromTmpl,
				subject:  subjTmpl,
				text:     textTmpl,
			}
		}

		compiled.templates[tmplName] = compiledTemplate{
			variables: declared,
			locales:   locales,
		}
	}

	return compiled, nil
}

func parseAndCheckTemplate(path, tmplName, locale, field, src string, allowed map[string]struct{}) (*template.Template, error) {
	t, err := template.New(tmplName + ":" + locale + ":" + field).Option("missingkey=error").Parse(src)
	if err != nil {
		return nil, fmt.Errorf("%s: template %q locale %q %s parse failed: %w", path, tmplName, locale, field, err)
	}
	if err := validateTemplateTree(t.Tree.Root, allowed); err != nil {
		return nil, fmt.Errorf("%s: template %q locale %q %s: %w", path, tmplName, locale, field, err)
	}
	return t, nil
}

func validateTemplateTree(node parse.Node, allowed map[string]struct{}) error {
	if node == nil {
		return nil
	}
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return nil
		}
		for _, child := range n.Nodes {
			if err := validateTemplateTree(child, allowed); err != nil {
				return err
			}
		}
	case *parse.ActionNode:
		return validateTemplateTree(n.Pipe, allowed)
	case *parse.IfNode:
		if err := validateTemplateTree(n.Pipe, allowed); err != nil {
			return err
		}
		if err := validateTemplateTree(n.List, allowed); err != nil {
			return err
		}
		return validateTemplateTree(n.ElseList, allowed)
	case *parse.RangeNode:
		if err := validateTemplateTree(n.Pipe, allowed); err != nil {
			return err
		}
		if err := validateTemplateTree(n.List, allowed); err != nil {
			return err
		}
		return validateTemplateTree(n.ElseList, allowed)
	case *parse.WithNode:
		if err := validateTemplateTree(n.Pipe, allowed); err != nil {
			return err
		}
		if err := validateTemplateTree(n.List, allowed); err != nil {
			return err
		}
		return validateTemplateTree(n.ElseList, allowed)
	case *parse.TemplateNode:
		return validateTemplateTree(n.Pipe, allowed)
	case *parse.PipeNode:
		if n == nil {
			return nil
		}
		for _, cmd := range n.Cmds {
			if err := validateTemplateTree(cmd, allowed); err != nil {
				return err
			}
		}
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if err := validateTemplateTree(arg, allowed); err != nil {
				return err
			}
		}
	case *parse.ChainNode:
		if err := validateTemplateTree(n.Node, allowed); err != nil {
			return err
		}
		if len(n.Field) > 0 {
			return fmt.Errorf("chained field access .%s is not allowed", strings.Join(n.Field, "."))
		}
	case *parse.FieldNode:
		if len(n.Ident) != 1 {
			return fmt.Errorf("nested field .%s is not allowed", strings.Join(n.Ident, "."))
		}
		if _, ok := allowed[n.Ident[0]]; !ok {
			return fmt.Errorf("undeclared variable %q", n.Ident[0])
		}
	}
	return nil
}

func treeReferencesField(node parse.Node, field string) bool {
	if node == nil {
		return false
	}
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return false
		}
		for _, child := range n.Nodes {
			if treeReferencesField(child, field) {
				return true
			}
		}
	case *parse.ActionNode:
		return treeReferencesField(n.Pipe, field)
	case *parse.IfNode:
		return treeReferencesField(n.Pipe, field) || treeReferencesField(n.List, field) || treeReferencesField(n.ElseList, field)
	case *parse.RangeNode:
		return treeReferencesField(n.Pipe, field) || treeReferencesField(n.List, field) || treeReferencesField(n.ElseList, field)
	case *parse.WithNode:
		return treeReferencesField(n.Pipe, field) || treeReferencesField(n.List, field) || treeReferencesField(n.ElseList, field)
	case *parse.TemplateNode:
		return treeReferencesField(n.Pipe, field)
	case *parse.PipeNode:
		if n == nil {
			return false
		}
		for _, cmd := range n.Cmds {
			if treeReferencesField(cmd, field) {
				return true
			}
		}
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if treeReferencesField(arg, field) {
				return true
			}
		}
	case *parse.ChainNode:
		return treeReferencesField(n.Node, field)
	case *parse.FieldNode:
		return len(n.Ident) == 1 && n.Ident[0] == field
	}
	return false
}

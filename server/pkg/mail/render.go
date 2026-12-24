package mail

import (
	"bytes"
	"embed"
	"fmt"
	htmltemplate "html/template"
	texttemplate "text/template"

	"golang.org/x/text/language"
)

// Kinds lists every mail accounts sends.
var Kinds = []Kind{KindVerification, KindPasswordReset, KindVerificationResend}

type Lang string

const (
	LangEN Lang = "en"
	LangJA Lang = "ja"
)

var Langs = []Lang{LangEN, LangJA}

var baseLangs = func() map[language.Base]Lang {
	m := make(map[language.Base]Lang, len(Langs))
	for _, l := range Langs {
		m[language.MustParseBase(string(l))] = l
	}
	return m
}()

// LangOf picks the template language by the tag's base language and falls
// back to English. An und or zero tag only has a guessed base, so it never
// matches.
func LangOf(t language.Tag) Lang {
	base, conf := t.Base()
	if conf != language.Exact {
		return LangEN
	}
	if l, ok := baseLangs[base]; ok {
		return l
	}
	return LangEN
}

type Data interface{ Kind() Kind }

type VerificationData struct {
	UserName  string
	ActionURL string
}

type PasswordResetData struct {
	UserName  string
	ActionURL string
}

type VerificationResendData struct {
	ActionURL string
}

func (VerificationData) Kind() Kind       { return KindVerification }
func (PasswordResetData) Kind() Kind      { return KindPasswordReset }
func (VerificationResendData) Kind() Kind { return KindVerificationResend }

//go:embed templates/*.tmpl
var templateFS embed.FS

type kindTemplates struct {
	text *texttemplate.Template
	html *htmltemplate.Template
}

// Renderer renders mails with the operator's settings.
type Renderer struct {
	templates map[Kind]map[Lang]kindTemplates
}

// NewRenderer refuses settings that a mail cannot show safely.
func NewRenderer(s Settings) (*Renderer, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	funcs := map[string]any{
		"serviceName":   func() string { return s.ServiceName },
		"supportEmail":  func() string { return s.SupportEmail },
		"communityName": func() string { return s.CommunityName },
		"communityURL":  func() string { return s.CommunityURL },
	}
	r := &Renderer{templates: make(map[Kind]map[Lang]kindTemplates, len(Kinds))}
	for _, k := range Kinds {
		r.templates[k] = make(map[Lang]kindTemplates, len(Langs))
		for _, l := range Langs {
			r.templates[k][l] = kindTemplates{
				text: texttemplate.Must(texttemplate.New("").Funcs(funcs).ParseFS(templateFS, textFile(k, l))),
				html: htmltemplate.Must(htmltemplate.New("").Funcs(funcs).ParseFS(templateFS, htmlFiles(k, l)...)),
			}
		}
	}
	return r, nil
}

// MustNewRenderer panics on settings that NewRenderer refuses.
func MustNewRenderer(s Settings) *Renderer {
	r, err := NewRenderer(s)
	if err != nil {
		panic(err)
	}
	return r
}

func textFile(k Kind, l Lang) string {
	return fmt.Sprintf("templates/%s.%s.txt.tmpl", k, l)
}

func htmlFiles(k Kind, l Lang) []string {
	return []string{
		"templates/layout.html.tmpl",
		fmt.Sprintf("templates/layout.%s.html.tmpl", l),
		fmt.Sprintf("templates/%s.%s.html.tmpl", k, l),
	}
}

// Render renders d in the user's language.
func (r *Renderer) Render(lang language.Tag, d Data) (Message, error) {
	byLang, ok := r.templates[d.Kind()]
	if !ok {
		return Message{}, fmt.Errorf("mail: no templates for kind %q", d.Kind())
	}
	t := byLang[LangOf(lang)]

	var subject, text, html bytes.Buffer
	if err := t.text.ExecuteTemplate(&subject, "subject", d); err != nil {
		return Message{}, err
	}
	if err := t.text.ExecuteTemplate(&text, "text", d); err != nil {
		return Message{}, err
	}
	if err := t.html.ExecuteTemplate(&html, "html", d); err != nil {
		return Message{}, err
	}
	return Message{kind: d.Kind(), subject: subject.String(), text: text.String(), html: html.String()}, nil
}

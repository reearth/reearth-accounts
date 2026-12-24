package mail

import (
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/language"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

var samples = map[Kind]Data{
	KindVerification: VerificationData{
		UserName:  "Alice",
		ActionURL: "https://auth.example.com/?user-verification-token=CODE",
	},
	KindPasswordReset: PasswordResetData{
		UserName:  "Alice",
		ActionURL: "https://auth.example.com/?pwd-reset-token=TOKEN",
	},
	KindVerificationResend: VerificationResendData{
		ActionURL: "https://verify.example.com/?mode=verifyEmail&oobCode=CODE",
	},
}

var (
	defaultRenderer = MustNewRenderer(DefaultSettings())
	// The service name holds HTML characters on purpose.
	otherOperator = Settings{
		ServiceName:   "Maps & <Data>",
		SupportEmail:  "help@example.com",
		CommunityName: "Forum",
		CommunityURL:  "https://forum.example.com/?a=1&b=2",
	}
)

func TestEveryKindHasEveryLang(t *testing.T) {
	for _, k := range Kinds {
		for _, l := range Langs {
			for _, name := range append([]string{textFile(k, l)}, htmlFiles(k, l)...) {
				_, err := fs.Stat(templateFS, name)
				assert.NoError(t, err, "kind %s lang %s", k, l)
			}

			d, ok := samples[k]
			require.True(t, ok, "no sample data for kind %s", k)
			m, err := defaultRenderer.Render(language.Make(string(l)), d)
			require.NoError(t, err, "kind %s lang %s", k, l)
			assert.Equal(t, k, m.Kind())
			assert.NotEmpty(t, m.Subject(), "kind %s lang %s", k, l)
			assert.NotEmpty(t, m.Text(), "kind %s lang %s", k, l)
			assert.NotEmpty(t, m.HTML(), "kind %s lang %s", k, l)
		}
	}
}

func TestNoOrphanTemplates(t *testing.T) {
	known := map[string]bool{}
	for _, k := range Kinds {
		for _, l := range Langs {
			known[textFile(k, l)] = true
			for _, name := range htmlFiles(k, l) {
				known[name] = true
			}
		}
	}

	names, err := fs.Glob(templateFS, "templates/*")
	require.NoError(t, err)
	for _, name := range names {
		assert.True(t, known[name], "%s belongs to no kind and lang in Kinds x Langs", name)
	}
}

func TestLangOf(t *testing.T) {
	tests := []struct {
		tag  language.Tag
		want Lang
	}{
		{language.Japanese, LangJA},
		{language.MustParse("ja-JP"), LangJA},
		{language.English, LangEN},
		{language.MustParse("en-GB"), LangEN},
		{language.Und, LangEN},
		{language.Tag{}, LangEN},
		{language.MustParse("und-JP"), LangEN},
		{language.French, LangEN},
		{language.MustParse("zh-Hant"), LangEN},
	}
	for _, tt := range tests {
		t.Run(tt.tag.String(), func(t *testing.T) {
			assert.Equal(t, tt.want, LangOf(tt.tag))
		})
	}
}

func TestRender_Golden(t *testing.T) {
	for _, tt := range []struct {
		dir      string
		renderer *Renderer
	}{
		{"testdata", defaultRenderer},
		{filepath.Join("testdata", "other_operator"), MustNewRenderer(otherOperator)},
	} {
		for _, k := range Kinds {
			for _, l := range Langs {
				base := filepath.Join(tt.dir, string(k)+"."+string(l))
				t.Run(base, func(t *testing.T) {
					m, err := tt.renderer.Render(language.Make(string(l)), samples[k])
					require.NoError(t, err)

					golden(t, base+".txt", "Subject: "+m.Subject()+"\n\n"+m.Text())
					golden(t, base+".html", m.HTML())
				})
			}
		}
	}
}

func TestRender_OtherOperatorNamesNoDefault(t *testing.T) {
	r := MustNewRenderer(otherOperator)
	for _, k := range Kinds {
		for _, l := range Langs {
			m, err := r.Render(language.Make(string(l)), samples[k])
			require.NoError(t, err)
			all := strings.ToLower(m.Subject() + m.Text() + m.HTML())
			for _, name := range []string{"re:earth", "reearth.io", "discord"} {
				assert.NotContains(t, all, name, "kind %s lang %s", k, l)
			}
			assert.NotContains(t, m.HTML(), "<Data>", "the service name is not HTML")
		}
	}
}

func TestRender_EmptyContactsLeaveOutTheirParagraph(t *testing.T) {
	const contact, community = "mailto:", "https://forum.example.com/"
	for _, l := range Langs {
		for _, tt := range []struct {
			name                       string
			edit                       func(*Settings)
			wantContact, wantCommunity bool
		}{
			{"both set", func(*Settings) {}, true, true},
			{"no support email", func(s *Settings) { s.SupportEmail = "" }, false, true},
			{"no community", func(s *Settings) { s.CommunityName, s.CommunityURL = "", "" }, true, false},
			{"no contact at all", func(s *Settings) { s.SupportEmail, s.CommunityURL = "", "" }, false, false},
		} {
			t.Run(string(l)+" "+tt.name, func(t *testing.T) {
				s := otherOperator
				tt.edit(&s)
				m, err := MustNewRenderer(s).Render(language.Make(string(l)), samples[KindVerification])
				require.NoError(t, err)
				assert.Equal(t, tt.wantContact, strings.Contains(m.HTML(), contact))
				assert.Equal(t, tt.wantCommunity, strings.Contains(m.HTML(), community))
				paragraphs := 3 // greeting, message, suffix
				if tt.wantContact {
					paragraphs++
				}
				if tt.wantCommunity {
					paragraphs++
				}
				assert.Equal(t, paragraphs, strings.Count(m.HTML(), "</p>"))
			})
		}
	}
}

func golden(t *testing.T, path, got string) {
	t.Helper()
	if *update {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(got), 0o644))
		return
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err, "run go test ./pkg/mail -update to create it")
	assert.Equal(t, string(want), got)
}

func TestRender_NoPlaceholderPreheader(t *testing.T) {
	for _, k := range Kinds {
		for _, l := range Langs {
			m, err := defaultRenderer.Render(language.Make(string(l)), samples[k])
			require.NoError(t, err)
			assert.NotContains(t, m.Subject()+m.Text()+m.HTML(), "This is preheader text", "kind %s lang %s", k, l)
		}
	}
}

func TestRender_UnsetLangIsEnglish(t *testing.T) {
	en, err := defaultRenderer.Render(language.English, samples[KindVerification])
	require.NoError(t, err)
	for _, tag := range []language.Tag{language.Und, {}, language.French} {
		m, err := defaultRenderer.Render(tag, samples[KindVerification])
		require.NoError(t, err)
		assert.Equal(t, en, m, tag.String())
	}
}

func TestRender_EscapesUserNameInHTML(t *testing.T) {
	name := `<script>alert("x")</script>`
	for _, l := range Langs {
		for _, d := range []Data{
			VerificationData{UserName: name, ActionURL: "https://auth.example.com/"},
			PasswordResetData{UserName: name, ActionURL: "https://auth.example.com/"},
		} {
			m, err := defaultRenderer.Render(language.Make(string(l)), d)
			require.NoError(t, err)
			assert.NotContains(t, m.HTML(), "<script>", "%s %s", d.Kind(), l)
			assert.Contains(t, m.HTML(), `&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;`, "%s %s", d.Kind(), l)
			assert.Contains(t, m.Text(), name, "the text part is not HTML")
		}
	}
}

func TestRender_HTMLEscapesActionURL(t *testing.T) {
	m, err := defaultRenderer.Render(language.English, VerificationResendData{ActionURL: `https://verify.example.com/?token=a"b&c<d`})
	require.NoError(t, err)
	assert.Contains(t, m.HTML(), `href="https://verify.example.com/?token=a%22b&amp;c%3cd"`)
	assert.NotRegexp(t, regexp.MustCompile(`a"b|c<d`), m.HTML())
	assert.Contains(t, m.Text(), `https://verify.example.com/?token=a"b&c<d`)
}

type unknownData struct{}

func (unknownData) Kind() Kind { return "unknown" }

func TestRender_UnknownKind(t *testing.T) {
	_, err := defaultRenderer.Render(language.English, unknownData{})
	assert.Error(t, err)
}

func BenchmarkRender_Verification(b *testing.B) {
	for b.Loop() {
		if _, err := defaultRenderer.Render(language.Japanese, samples[KindVerification]); err != nil {
			b.Fatal(err)
		}
	}
}

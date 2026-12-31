// Package atlas provides address formats, postal code rules, provinces and
// translated labels for every country.
//
// All data is generated from published sources and checked at build time:
// every country, province and language has explicit values, so nothing here
// falls back to another value at runtime.
package atlas

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
)

//go:embed data/countries.json data/provinces.json data/languages.json data/postal_provinces.json data/i18n/*.json
var files embed.FS

// Country is one country's address rules.
type Country struct {
	Code string `json:"-"`
	// Layout lists form rows in writing order; fields on a row share a line.
	Layout [][]string `json:"layout"`
	// Envelope is the printed form, one template per line with {field} placeholders.
	Envelope []string `json:"envelope"`
	// EnvelopeLatin is the Latin-order printed form of a country written in its
	// own script, used when the reader's language is not in EnvelopeLanguages.
	EnvelopeLatin     []string `json:"envelope_latin"`
	EnvelopeLanguages []string `json:"envelope_languages"`
	// ProvincePrint is "code" where postal convention prints the code's suffix
	// (CA, NSW, SP) and "name" elsewhere.
	ProvincePrint string `json:"province_print"`
	// Required lists the fields a deliverable address needs.
	Required []string `json:"required"`
	// Uppercase lists fields written in capitals on an envelope.
	Uppercase    []string  `json:"uppercase"`
	CityKind     string    `json:"city_kind"`
	DistrictKind *string   `json:"district_kind"`
	Province     *Province `json:"province"`
	Postal       *Postal   `json:"postal"`
}

// Province describes a country's province field.
type Province struct {
	Kind  string   `json:"kind"`
	Codes []string `json:"codes"`
}

// ProvinceInfo is one province.
type ProvinceInfo struct {
	Country string   `json:"country"`
	Local   string   `json:"local"`
	Latin   string   `json:"latin"`
	Aliases []string `json:"aliases"`
}

// Postal holds a country's postal code rules.
type Postal struct {
	Kind      string        `json:"kind"`
	Pattern   string        `json:"pattern"`
	Examples  []string      `json:"examples"`
	Required  bool          `json:"required"`
	Uppercase bool          `json:"uppercase"`
	Strip     string        `json:"strip"`
	Insert    []PostalOp    `json:"insert"`
	Prefix    *PostalPrefix `json:"prefix"`
	// TypedPrefixes are letters people put before the code ("D-10115"); they
	// are dropped from what is typed. Longest first.
	TypedPrefixes []string `json:"typed_prefixes"`
	MaxLength     int      `json:"max_length"`
	InputMode     string   `json:"input_mode"`

	re *regexp.Regexp
}

// PostalOp inserts Char after the first After characters, or before the last
// BeforeLast characters, of the compact code.
type PostalOp struct {
	Char           string `json:"char"`
	After          int    `json:"after,omitempty"`
	BeforeLast     int    `json:"before_last,omitempty"`
	OnlyWhenLength []int  `json:"only_when_length,omitempty"`
	OnlyWhenMatch  string `json:"only_when_match,omitempty"`
	UnlessMatch    string `json:"unless_match,omitempty"`

	only, unless *regexp.Regexp
}

// PostalPrefix is written on mail before the code but is not part of it.
type PostalPrefix struct {
	Text     string `json:"text"`
	Required bool   `json:"required"`
}

// Locale holds one language's labels and names.
type Locale struct {
	Labels    map[string]string `json:"labels"`
	Countries map[string]string `json:"countries"`
	Provinces map[string]string `json:"provinces"`
}

var (
	ErrUnknownCountry  = errors.New("atlas: unknown country")
	ErrUnknownLanguage = errors.New("atlas: unknown language")
	ErrNoPostalCode    = errors.New("atlas: country has no postal codes")
	ErrPostalInvalid   = errors.New("atlas: invalid postal code")
)

var (
	loadOnce  sync.Once
	countries map[string]*Country
	provinces map[string]*ProvinceInfo
	aliases   map[string]string
	languages []string
	locales   sync.Map // lang -> *Locale
)

func mustRead(name string, v any) {
	b, err := files.ReadFile(name)
	if err != nil {
		panic(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		panic(fmt.Errorf("atlas: %s: %w", name, err))
	}
}

func load() {
	loadOnce.Do(func() {
		mustRead("data/countries.json", &countries)
		mustRead("data/provinces.json", &provinces)
		mustRead("data/languages.json", &languages)
		aliases = map[string]string{}
		for code, c := range countries {
			c.Code = code
			if c.Postal != nil {
				c.Postal.re = regexp.MustCompile("^(?:" + c.Postal.Pattern + ")$")
				for i := range c.Postal.Insert {
					op := &c.Postal.Insert[i]
					if op.OnlyWhenMatch != "" {
						op.only = regexp.MustCompile(op.OnlyWhenMatch)
					}
					if op.UnlessMatch != "" {
						op.unless = regexp.MustCompile(op.UnlessMatch)
					}
				}
			}
		}
		for code, p := range provinces {
			for _, a := range p.Aliases {
				aliases[a] = code
			}
		}
	})
}

// Countries returns every country code, sorted.
func Countries() []string {
	load()
	out := make([]string, 0, len(countries))
	for c := range countries {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// Get returns a country's rules.
func Get(code string) (*Country, error) {
	load()
	if c, ok := countries[strings.ToUpper(code)]; ok {
		return c, nil
	}
	return nil, ErrUnknownCountry
}

// Languages returns every supported language code.
func Languages() []string { load(); return append([]string(nil), languages...) }

// LocaleFor returns one language's labels and names.
func LocaleFor(lang string) (*Locale, error) {
	load()
	if v, ok := locales.Load(lang); ok {
		return v.(*Locale), nil
	}
	b, err := files.ReadFile("data/i18n/" + lang + ".json")
	if err != nil {
		return nil, ErrUnknownLanguage
	}
	var l Locale
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, err
	}
	locales.Store(lang, &l)
	return &l, nil
}

// ProvinceByCode returns a province, resolving a retired code to its successor.
func ProvinceByCode(code string) (string, *ProvinceInfo, bool) {
	load()
	code = strings.ToUpper(code)
	if to, ok := aliases[code]; ok {
		code = to
	}
	p, ok := provinces[code]
	return code, p, ok
}

// NormalizePostal returns the standard written form of a postal code. It also
// reads full-width characters ("１００－０００１"), the postal mark 〒 and a
// country sign before the code ("D-10115").
func (c *Country) NormalizePostal(input string) (string, error) {
	p := c.Postal
	if p == nil {
		return "", ErrNoPostalCode
	}
	compact := p.compact(input)
	out := p.apply(compact)
	if !p.re.MatchString(out) {
		for _, pre := range p.TypedPrefixes {
			if rest, ok := strings.CutPrefix(compact, pre); ok && rest != "" {
				if got := p.apply(rest); p.re.MatchString(got) {
					return got, nil
				}
			}
		}
		return "", ErrPostalInvalid
	}
	return out, nil
}

// compact reduces what was typed to the code's own characters in capitals.
func (p *Postal) compact(input string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '！' && r <= '～': // full-width forms of ASCII
			r -= '！' - '!'
		case r == '‐' || r == '‑' || r == '‒' || r == '–' || r == '—' || r == '―' || r == '−' || r == '﹣' || r == 'ー' || r == 'ｰ':
			r = '-'
		case r == '〒' || r == '〠' || r == '〶':
			return -1
		case r == 'ı' || r == 'İ': // i on a Turkish keyboard
			return 'I'
		case r == '\u200b' || r == '\u200c' || r == '\u200d' || r == '\u200e' || r == '\u200f' || r == '\u2060' || r == '\ufeff':
			return -1
		case r >= '\t' && r <= '\r' || r == '\u0085' || r == '\u00a0' || r == '\u1680' || r >= '\u2000' && r <= '\u200a' ||
			r == '\u2028' || r == '\u2029' || r == '\u202f' || r == '\u205f' || r == '\u3000':
			r = ' '
		}
		if strings.ContainsRune(p.Strip, r) {
			return -1
		}
		if r >= 'a' && r <= 'z' {
			r -= 'a' - 'A'
		}
		return r
	}, input)
}

// apply puts the country's separators into a compact code.
func (p *Postal) apply(s string) string {
	var b []byte
	from := 0
	// Operations are in order of position, so one pass writes the result.
	for _, op := range p.Insert {
		if len(op.OnlyWhenLength) > 0 && !slices.Contains(op.OnlyWhenLength, len(s)) {
			continue
		}
		if op.only != nil && !op.only.MatchString(s) || op.unless != nil && op.unless.MatchString(s) {
			continue
		}
		at := op.After
		if op.BeforeLast > 0 {
			at = len(s) - op.BeforeLast
		}
		if at > from && at < len(s) {
			b = append(append(b, s[from:at]...), op.Char...)
			from = at
		}
	}
	if from == 0 {
		return s
	}
	return string(append(b, s[from:]...))
}

// postalProvinces is one country's part of data/postal_provinces.json.
type postalProvinces struct {
	// Key is how many leading characters of a code decide.
	Key int `json:"key"`
	// Sets are the province lists, each a space-separated string.
	Sets []string `json:"sets"`
	// Starts holds one record per range in order: the first key, then the
	// number of its set in two base 36 digits, 00 where nothing is known.
	Starts string `json:"starts"`
}

var loadPostalProvinces = sync.OnceValue(func() map[string]postalProvinces {
	var m map[string]postalProvinces
	mustRead("data/postal_provinces.json", &m)
	return m
})

// ProvincesForPostal returns the ISO codes of the provinces a postal code can
// belong to, most likely first. A code used on both sides of a border returns
// every province. known is false when there is no data for the country or the
// code, and when the code is not valid: say nothing about the province then.
func ProvincesForPostal(country, postal string) (codes []string, known bool) {
	c, err := Get(country)
	if err != nil {
		return nil, false
	}
	pp, ok := loadPostalProvinces()[c.Code]
	if !ok {
		return nil, false
	}
	code, err := c.NormalizePostal(postal)
	if err != nil {
		return nil, false
	}
	var buf [16]byte
	key := buf[:0]
	for i := 0; i < len(code) && len(key) < pp.Key; i++ {
		if code[i] != ' ' && code[i] != '-' {
			key = append(key, code[i])
		}
	}
	size := pp.Key + 2
	n := sort.Search(len(pp.Starts)/size, func(i int) bool {
		return pp.Starts[i*size:i*size+pp.Key] > string(key)
	})
	if n == 0 || len(key) < pp.Key {
		return nil, false
	}
	set := base36(pp.Starts[n*size-2])*36 + base36(pp.Starts[n*size-1])
	if set == 0 {
		return nil, false
	}
	return strings.Fields(pp.Sets[set-1]), true
}

func base36(b byte) int {
	if b <= '9' {
		return int(b - '0')
	}
	return int(b-'A') + 10
}

// PostalProvinceCountries lists the countries ProvincesForPostal has data for,
// sorted.
func PostalProvinceCountries() []string {
	m := loadPostalProvinces()
	out := make([]string, 0, len(m))
	for c := range m {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// Address is an address in atlas fields. ProvinceCode and CountryCode are codes.
type Address struct {
	FirstName, LastName, Company, Address1, Address2, District, City string
	ProvinceCode, PostalCode, CountryCode, Phone                     string
}

// Format returns the address as printed lines in the given language: the
// country's envelope order, province and country names from that language.
func Format(a Address, lang string) ([]string, error) {
	c, err := Get(a.CountryCode)
	if err != nil {
		return nil, err
	}
	l, err := LocaleFor(lang)
	if err != nil {
		return nil, err
	}
	upper := map[string]bool{}
	for _, f := range c.Uppercase {
		upper[f] = true
	}
	vals := map[string]string{
		"first_name": a.FirstName, "last_name": a.LastName, "company": a.Company,
		"address1": a.Address1, "address2": a.Address2, "district": a.District, "city": a.City,
		"province_code": provincePrinted(c, l, a.ProvinceCode), "postal_code": a.PostalCode,
	}
	envelope := c.Envelope
	if c.EnvelopeLatin != nil && !slices.Contains(c.EnvelopeLanguages, strings.Split(lang, "-")[0]) {
		envelope = c.EnvelopeLatin
	}
	ph := regexp.MustCompile(`\{([a-z_0-9]+)\}`)
	var out []string
	for _, tpl := range envelope {
		line := ph.ReplaceAllStringFunc(tpl, func(m string) string {
			f := m[1 : len(m)-1]
			v := vals[f]
			if upper[f] {
				v = strings.ToUpper(v)
			}
			return v
		})
		line = strings.Join(strings.Fields(line), " ")
		line = strings.Trim(line, " ,-")
		if line != "" {
			out = append(out, line)
		}
	}
	out = append(out, l.Countries[c.Code])
	return out, nil
}

// provincePrinted is a province as an address prints it: the code's suffix
// where postal convention uses it (US-CA prints CA), otherwise its name.
func provincePrinted(c *Country, l *Locale, code string) string {
	code = strings.ToUpper(code)
	if c.ProvincePrint == "code" {
		if i := strings.IndexByte(code, '-'); i > 0 {
			suffix := code[i+1:]
			if strings.Trim(suffix, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" {
				return suffix
			}
		}
	}
	return l.Provinces[code]
}

package store

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// maxOpenLetters is how many letters of a word may stand for two: every one
	// doubles the spellings to look up.
	maxOpenLetters = 9
	// minKnownStart is the shortest beginning, in letters, that tells how a word
	// is written that the index does not hold.
	minKnownStart = 4
)

// turkishEnding matches what Turkish adds to a word, typed without Turkish
// letters. It keeps English words that begin like a Turkish one as they are.
var turkishEnding = regexp.MustCompile(`^(?:l[ae]r|l[ae]|l[ae][ns]|l[iu][kg]?|s[iu]z?|[iu]|n?[iu]n|n[iu]|n[ae]|y[aeiu]|yl[ae]|y[dt][iu]|[iu][gs]|[ae]|[dt][ae]n?|ki|` +
	`c[iu]|c[ae]|[iu]?[mn]?[iu]z|[iu]?m|m[ae]|m[ae]k|[dt][iu]|[dt][iu]r|[dt][iu][kg]|m[iu]s|[iu]?yor|[ae]c[ae][kg]|[ae]r|[iu][rlp]|[ae]n|[ae]bil|s[ae]|k)+$`)

// TurkishLetters returns a word typed without the Turkish letters the way the
// passages write it: "sağlık" for "saglik". A word they do not hold is written
// like the longest beginning of it that they do, with the ending that the vowels
// ask for: "kaçırdı" after "kaçırmak". The word comes back as it is when most
// passages write it so, and when the index knows nothing like it. It is for the
// index of a Turkish text, which holds every word with a Turkish letter without
// it too.
func (s *Store) TurkishLetters(ctx context.Context, word string) (string, error) {
	plain := strings.ToLower(word)
	open := 0
	for _, r := range plain {
		if r >= utf8.RuneSelf || !unicode.IsLetter(r) {
			return word, nil
		}
		if turkishTwin(r) != r {
			open++
		}
	}
	if open == 0 || len(plain) < 2 {
		return word, nil
	}
	if open <= maxOpenLetters {
		written, err := s.usualSpelling(ctx, plain, false)
		if err != nil {
			return word, err
		}
		if written != "" {
			return likeCase(word, written), nil
		}
	}
	if w := questionWord(plain); w != "" {
		return likeCase(word, w), nil
	}
	for n := len(plain); n >= minKnownStart; n-- {
		if n < len(plain) && turkishTwin(rune(plain[n])) != rune(plain[n]) {
			open--
		}
		if open > maxOpenLetters || n < len(plain) && !turkishEnding.MatchString(plain[n:]) {
			continue
		}
		written, err := s.usualSpelling(ctx, plain[:n], true)
		if err != nil {
			return word, err
		}
		if written != "" {
			return likeCase(word, withEnding(written, plain[n:])), nil
		}
	}
	return word, nil
}

// usualSpelling is how most passages write a word given without Turkish letters,
// or the beginning of words; "" when none holds it.
func (s *Store) usualSpelling(ctx context.Context, plain string, beginning bool) (string, error) {
	spellings := []string{""}
	for _, r := range plain {
		twin := turkishTwin(r)
		for i, n := 0, len(spellings); i < n; i++ {
			if twin != r {
				spellings = append(spellings, spellings[i]+string(twin))
			}
			spellings[i] += string(r)
		}
	}
	args := make([]any, len(spellings))
	for i, w := range spellings {
		args[i] = w
	}
	match := `term = w`
	if beginning {
		match = `term >= w AND term < w || char(1114111)`
	}
	rows, err := s.reader.QueryContext(ctx, `WITH spelling(w) AS (VALUES (?)`+strings.Repeat(`,(?)`, len(args)-1)+`)
		SELECT w, sum(doc) FROM spelling CROSS JOIN lex_vocab ON `+match+` GROUP BY w`, args...)
	if err != nil {
		return "", fmt.Errorf("reading spellings of %q: %w", plain, err)
	}
	defer rows.Close()
	type spelling struct {
		word string
		doc  int64
	}
	var found []spelling
	all := int64(0)
	for rows.Next() {
		var w spelling
		if err := rows.Scan(&w.word, &w.doc); err != nil {
			return "", fmt.Errorf("reading spellings of %q: %w", plain, err)
		}
		if w.word == plain {
			all = w.doc // the other spellings are in it
		} else {
			found = append(found, w)
		}
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("reading spellings of %q: %w", plain, err)
	}
	slices.SortFunc(found, func(a, b spelling) int { return cmp.Or(cmp.Compare(b.doc, a.doc), strings.Compare(a.word, b.word)) })
	for _, w := range found {
		if all > 0 && 2*w.doc <= all {
			break
		}
		if ok, err := s.writtenWithDotlessI(ctx, w.word, beginning); err != nil {
			return "", err
		} else if ok {
			return w.word, nil
		}
	}
	if all > 0 {
		return plain, nil
	}
	return "", nil
}

// maxCapitalsRead is how many passages are looked at for a word in small letters.
const maxCapitalsRead = 50

// writtenWithDotlessI reports whether a spelling is one that somebody wrote. The
// index reads the I of IBAN, WIFI and "FATURA TARIHI" as ı, as it is in KAPI. When
// ı is the only Turkish letter of the word, a passage must hold it in small letters.
func (s *Store) writtenWithDotlessI(ctx context.Context, word string, beginning bool) (bool, error) {
	if !strings.ContainsRune(word, 'ı') || strings.ContainsAny(word, "çğöşü") {
		return true, nil
	}
	match := `"` + word + `"`
	if beginning {
		match += "*"
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT p.text FROM lex JOIN passages p ON p.id = lex.rowid WHERE lex MATCH ? LIMIT ?`, match, maxCapitalsRead)
	if err != nil {
		return false, fmt.Errorf("reading passages with %q: %w", word, err)
	}
	defer rows.Close()
	_, size := utf8.DecodeRuneInString(word)
	atStart := "" // with a capital at the start of a sentence: Isı
	if strings.ContainsRune(word[size:], 'ı') {
		atStart = strings.ToUpperSpecial(unicode.TurkishCase, word[:size]) + word[size:]
	}
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return false, fmt.Errorf("reading passages with %q: %w", word, err)
		}
		if strings.Contains(text, word) || atStart != "" && strings.Contains(text, atStart) {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("reading passages with %q: %w", word, err)
	}
	return false, nil
}

// questionWord writes the words that questions hold and documents often do not;
// "" for others.
func questionWord(plain string) string {
	switch plain {
	case "kac":
		return "kaç"
	case "kaci":
		return "kaçı"
	case "kacinci":
		return "kaçıncı"
	case "kacta":
		return "kaçta"
	case "nasil":
		return "nasıl"
	case "nicin":
		return "niçin"
	}
	return ""
}

// withEnding adds an ending typed without Turkish letters to a beginning. The
// vowels of an ending follow the vowel before them, a g between vowels is ğ, a c
// after a voiceless consonant is ç, and "mis" is a past tense. The endings "ki"
// and "ebil" keep their i after any vowel.
func withEnding(start, ending string) string {
	out := []rune(start)
	vowel := ' '
	for _, r := range out {
		if isVowel(r) {
			vowel = r
		}
	}
	rest := []rune(ending)
	for i, r := range rest {
		last := out[len(out)-1]
		switch {
		case r == 'i' && (last == 'k' && endsInAny(out, "dak", "tak") || last == 'b' && i+1 < len(rest) && rest[i+1] == 'l'):
		case r == 'i' && strings.ContainsRune("aıou", vowel):
			r = 'ı'
		case r == 'u' && strings.ContainsRune("eiöü", vowel):
			r = 'ü'
		case r == 'g' && isVowel(last) && i+1 < len(rest) && isVowel(rest[i+1]):
			r = 'ğ'
		case r == 'c' && strings.ContainsRune("fstkçşhp", last):
			r = 'ç'
		case r == 's' && strings.ContainsRune("ıiuü", last) && len(out) > 1 && out[len(out)-2] == 'm':
			r = 'ş'
		}
		if isVowel(r) {
			vowel = r
		}
		out = append(out, r)
	}
	return string(out)
}

func endsInAny(word []rune, endings ...string) bool {
	return slices.ContainsFunc(endings, func(e string) bool { return strings.HasSuffix(string(word), e) })
}

func isVowel(r rune) bool { return strings.ContainsRune("aeıioöuü", r) }

// turkishTwin is the Turkish letter that is typed as r on other keyboards, or r.
func turkishTwin(r rune) rune {
	switch r {
	case 'c':
		return 'ç'
	case 'g':
		return 'ğ'
	case 'i':
		return 'ı'
	case 'o':
		return 'ö'
	case 's':
		return 'ş'
	case 'u':
		return 'ü'
	}
	return r
}

// likeCase writes a word with its capitals where typed has them. A word without a
// Turkish letter stays as it was typed: API is not APİ.
func likeCase(typed, written string) string {
	if written == strings.ToLower(typed) {
		return typed
	}
	out := []rune(written)
	for i, r := range typed { // ASCII: bytes are letters
		if unicode.IsUpper(r) && i < len(out) {
			out[i] = unicode.TurkishCase.ToUpper(out[i])
		}
	}
	return string(out)
}

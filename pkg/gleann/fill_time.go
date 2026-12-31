package gleann

const (
	// fillFactor is how many times TopK passages a search limited to a time returns at
	// most when they are short (WithFilledTime).
	fillFactor = 4
	// fillPassage is the size in characters that TopK counts a passage as there.
	fillPassage = 1500
)

// WithFilledTime is for a search whose results a model reads to answer a question.
// "What did I pay for electricity in 2026?" is answered by all documents of that time,
// not by the ten that say it best, and ten bills or messages are a page of text where
// ten passages of a report are ten pages. So when DateFrom or DateTo limit the search,
// passages after the first TopK are returned as well, as long as all of them together
// are no longer than TopK passages of a usual size, and up to four times TopK. A
// search for the newest or the oldest document is about the first ones and stays as
// it is, and so does one without dates.
func WithFilledTime() SearchOption {
	return func(c *SearchConfig) { c.FillTime = true }
}

// fills reports whether the search returns more than TopK short passages.
func (c SearchConfig) fills() bool {
	return c.FillTime && c.Order == "" && (c.DateFrom != "" || c.DateTo != "")
}

// filled is how many of n passages fill a context for topK of them; size is the length
// of the text of one.
func filled(n, topK int, size func(i int) int) int {
	total := 0
	for i := range n {
		total += size(i)
		if i >= topK && (i >= topK*fillFactor || total > topK*fillPassage) {
			return i
		}
	}
	return n
}

// FilledTopK is how many of the results of several indexes, ranked together, belong in
// a context for topK passages of a search with opts: topK, or more of them as
// WithFilledTime says. size is the length of the text of result i of n.
func FilledTopK(opts []SearchOption, n, topK int, size func(i int) int) int {
	var c SearchConfig
	for _, o := range opts {
		o(&c)
	}
	if topK <= 0 || !c.fills() {
		return topK
	}
	return filled(n, topK, size)
}

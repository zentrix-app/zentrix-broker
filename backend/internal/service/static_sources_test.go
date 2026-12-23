package service

// staticSources is a fixed StatementSources for tests.
type staticSources map[string]StatementSource

func (s staticSources) Statements() map[string]StatementSource { return s }

func (s staticSources) Statement(code string) (StatementSource, error) {
	src, ok := s[code]
	if !ok {
		return StatementSource{}, ErrUnknownSource
	}
	return src, nil
}

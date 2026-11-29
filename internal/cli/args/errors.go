package args

// ErrorKind is the category of a ParseError.
type ErrorKind int

// Parse error categories.
const (
	UnknownOption ErrorKind = iota
	AmbiguousOption
	MissingValue
	// UnexpectedValue is a flag given an inline value that is not a boolean.
	UnexpectedValue
	MissingRequired
	TooManyArgs
	// ForeignOption is a token a Parser.Refuse hook claimed (another tool's flag).
	ForeignOption
	// InvalidValue is a value an Opt.Check refused.
	InvalidValue
)

// ParseError is an argument vector that does not match a command.
type ParseError struct {
	Kind ErrorKind
	// Token is the offending option or argument, or the name of the missing parameter.
	Token string
	Msg   string
}

func (e *ParseError) Error() string { return e.Msg }

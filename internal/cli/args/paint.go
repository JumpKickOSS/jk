package args

// Role is what a piece of help or error text is, for a Painter to colour.
type Role int

// The roles help and usage errors paint.
const (
	RoleSectionHeading Role = iota // "Usage:", "Options:", group headings
	RoleCommandName                // command and option names
	RoleParamLabel                 // "<FILE>", " <COMMAND> [OPTIONS]"
	RoleErrorLabel                 // "error:"
	RoleHighlight                  // the offending token
	RoleSuccess                    // the suggested name in a tip
	RoleHelpHint                   // "--help" in the closing hint
)

// Painter styles text for one stream. The terminal layer supplies the themed one; Plain leaves
// text as it is.
type Painter interface {
	Paint(role Role, text string) string
}

// Plain is the Painter for a stream that carries no ANSI.
var Plain Painter = plain{}

type plain struct{}

func (plain) Paint(_ Role, text string) string { return text }

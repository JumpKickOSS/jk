package release

// Form is the form of a project this release reads: the shape of what jk writes into a project
// (its lock, its agents' wiring, its caches), recorded in the project's lock (JK-41ZN1). A release
// that changes what it writes into projects moves it by one; every other release keeps it. Each
// archive carries it as the file FormFile at its root, and the release index (index.go) names,
// per form, the newest release that reads it.
const Form = 2

// ReadsSince is the oldest form whose project files this release reads as they are: a lock or an
// agent wiring of a form from ReadsSince to Form is in a layout this release parses, so where jk
// may not write (CI, updates off) it runs from them unchanged, and elsewhere regenerating them is
// writing them back at Form. A release that changes the layout of the lock or of the wiring sets
// it to its own Form; one that changes only what they hold keeps it.
const ReadsSince = 2

// FormFile is the file at the root of a release archive, and so of <home>/versions/<v>/, holding
// the release's Form as decimal digits and a newline.
const FormFile = "FORM"

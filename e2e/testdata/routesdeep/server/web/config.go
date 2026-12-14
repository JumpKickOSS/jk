package web

// configTemplate is the script the server renders for its pages.
const configTemplate = `
window.DEEP_USER = {{ json .user }};
window.DEEP_VERSION = "{{ .version }}";
`

// Template is the page script's template.
func Template() string { return configTemplate }

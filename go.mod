module jumpkick.build/jk

go 1.27.5

// npm packages with Go files among their own (flatted).
ignore ./web/node_modules

require (
	github.com/google/go-containerregistry v0.22.1
	github.com/odvcencio/gotreesitter v0.59.0
	github.com/pelletier/go-toml/v2 v2.4.3
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.3
	github.com/tetratelabs/wazero v1.12.0
	github.com/ulikunitz/xz v0.5.18
	golang.org/x/sys v0.51.0
	golang.org/x/term v0.49.0
	golang.org/x/text v0.45.0
	golang.org/x/tools v0.54.0
)

require (
	github.com/opencontainers/go-digest v1.0.0 // indirect
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
)

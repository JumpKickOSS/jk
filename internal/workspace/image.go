package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Image is a manifest's [image] table: what any language's container image has. A nil map or an
// empty field was not written.
type Image struct {
	Base, Name, Registry, Tag, User, Engine string
	Ports                                   []int
	Env, Labels                             map[string]string
	Platforms                               []string
	// Files are what else goes into the image, by where it goes: each names a member, whose build
	// makes it, or a path below the member's directory.
	Files []ImageFile
	// Referrers false keeps jk from attaching documents to a pushed image: what it holds, where the
	// pack says it, and how it was built.
	Referrers *bool
}

// ImageFile is one entry of [image.files].
type ImageFile struct{ From, To string }

var imagePlatform = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^linux/[a-z0-9]+$`) })

// UserImage is the [image] table of a person's own config.toml, which lies under every project's; none
// when there is no such file or table.
func UserImage(file string) (Image, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return Image{}, nil
	}
	if err != nil {
		return Image{}, err
	}
	doc, err := parseDocument(file, data)
	if err != nil {
		return Image{}, err
	}
	v, ok := doc.root["image"]
	if !ok {
		return Image{}, nil
	}
	out, _, err := (&Manifest{File: file, doc: doc, Lanes: []Table{{Name: "image", Value: v}}}).Image()
	return out, err
}

// Image is the manifest's [image] table, and whether it has one.
func (m *Manifest) Image() (Image, bool, error) {
	var out Image
	if m == nil {
		return out, false, nil
	}
	t, ok := m.Table("image")
	if !ok {
		return out, false, nil
	}
	bad := func(key, format string, args ...any) error {
		return errorf(m.At("image", key), "[image] %s: %s", key, fmt.Sprintf(format, args...))
	}
	vals, ok := t.Value.(map[string]any)
	if !ok {
		return out, true, errorf(m.At("image"), "image is a table: write [image]")
	}
	for _, f := range []struct {
		key string
		to  *string
	}{{"base", &out.Base}, {"name", &out.Name}, {"registry", &out.Registry}, {"tag", &out.Tag}, {"user", &out.User}, {"engine", &out.Engine}} {
		v, ok := vals[f.key]
		if !ok {
			continue
		}
		s, ok := v.(string)
		if n, isInt := v.(int64); isInt && f.key == "user" {
			s, ok = fmt.Sprint(n), true
		}
		if s = strings.TrimSpace(s); !ok || s == "" {
			return out, true, bad(f.key, "want a string")
		}
		*f.to = s
	}
	if v, ok := vals["referrers"]; ok {
		b, ok := v.(bool)
		if !ok {
			return out, true, bad("referrers", "want true or false")
		}
		out.Referrers = &b
	}
	if v, ok := vals["ports"]; ok {
		list, ok := v.([]any)
		if !ok {
			return out, true, bad("ports", "want a list of port numbers")
		}
		out.Ports = []int{}
		for _, e := range list {
			n, ok := e.(int64)
			if !ok || n < 1 || n > 65535 {
				return out, true, bad("ports", "%v is not a port number", e)
			}
			out.Ports = append(out.Ports, int(n))
		}
	}
	if v, ok := vals["platforms"]; ok {
		list, ok := v.([]any)
		if !ok || len(list) == 0 {
			return out, true, bad("platforms", `want a list such as ["linux/amd64", "linux/arm64"]`)
		}
		for _, e := range list {
			s, _ := e.(string)
			if !imagePlatform().MatchString(s) {
				return out, true, bad("platforms", `%v is not a platform of an image: write "linux/amd64" or "linux/arm64"`, e)
			}
			if !slices.Contains(out.Platforms, s) {
				out.Platforms = append(out.Platforms, s)
			}
		}
	}
	for _, f := range []struct {
		key string
		to  *map[string]string
	}{{"env", &out.Env}, {"labels", &out.Labels}} {
		v, ok := vals[f.key]
		if !ok {
			continue
		}
		t, ok := v.(map[string]any)
		if !ok {
			return out, true, bad(f.key, "want a table of strings")
		}
		*f.to = map[string]string{}
		for _, k := range slices.Sorted(maps.Keys(t)) {
			switch v := t[k].(type) {
			case string:
				(*f.to)[k] = v
			case int64, bool:
				(*f.to)[k] = fmt.Sprint(v)
			default:
				return out, true, bad(f.key, "%s: want a string", k)
			}
		}
	}
	if v, ok := vals["files"]; ok {
		t, ok := v.(map[string]any)
		if !ok {
			return out, true, bad("files", `want a table: "<member or path>" = "/<where it goes>"`)
		}
		for _, k := range slices.Sorted(maps.Keys(t)) {
			to, _ := t[k].(string)
			if !strings.HasPrefix(to, "/") || strings.Contains(to, `\`) || slices.Contains(strings.Split(to, "/"), "..") || path.Clean(to) == "/" {
				return out, true, bad("files", "%q goes to %v: want an absolute path in the image", k, t[k])
			}
			from := path.Clean(k)
			if k == "" || strings.HasPrefix(from, "/") || strings.Contains(k, `\`) || from == ".." || strings.HasPrefix(from, "../") {
				return out, true, bad("files", "%q: want a member of the workspace, or a path below this directory", k)
			}
			out.Files = append(out.Files, ImageFile{From: from, To: to})
		}
	}
	return out, true, nil
}

// Over is i with what it does not write taken from the root's: where images go, what they run on
// (withBase: only for a member of the root's own language), variables and labels each by name. A
// name, ports and files are a member's own.
func (i Image) Over(root Image, withBase bool) Image {
	or := func(v *string, d string) {
		if *v == "" {
			*v = d
		}
	}
	or(&i.Registry, root.Registry)
	or(&i.Tag, root.Tag)
	or(&i.Engine, root.Engine)
	if withBase {
		or(&i.Base, root.Base)
		or(&i.User, root.User)
	}
	if len(i.Platforms) == 0 {
		i.Platforms = root.Platforms
	}
	if i.Referrers == nil {
		i.Referrers = root.Referrers
	}
	merge := func(v, d map[string]string) map[string]string {
		if len(d) == 0 {
			return v
		}
		out := maps.Clone(d)
		maps.Copy(out, v)
		return out
	}
	i.Env, i.Labels = merge(i.Env, root.Env), merge(i.Labels, root.Labels)
	return i
}

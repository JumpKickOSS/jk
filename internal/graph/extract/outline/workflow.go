package outline

import (
	"path"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// githubWorkflow reads a GitHub Actions workflow: the workflow, its triggers, and each job (a job
// anchor it defines, those it needs used) with its runner, container and service images, and
// steps: each step by its name, the action it uses or the command it runs, and each command line
// of a run script (the files it runs by path linked). The variables it sets and reads are the
// envconfig extractor's.
func githubWorkflow(d *doc, r *node) {
	name := r.str("name")
	if name == "" {
		name = path.Base(d.path)
	}
	first, last := spanOf(r.kids)
	wf := d.add(decl{name: name, kind: graph.KindModule, sub: "workflow", line: first, col: valCol(d, r.get("name")), end: last, sig: "workflow " + name})
	on := r.get("on")
	if on == nil {
		on = r.get("true") // YAML 1.1 reads a bare on as true
	}
	if on != nil {
		var evs []string
		for _, s := range on.scalars() {
			evs = append(evs, s.val)
		}
		for _, k := range on.kids {
			if k.key != "" {
				evs = append(evs, k.key)
			}
		}
		d.add(decl{parent: wf, name: "on", kind: graph.KindProperty, sub: "trigger", line: on.line, col: on.col, end: on.end, sig: "on " + strings.Join(evs, ", ")})
	}
	for _, j := range r.get("jobs").children() {
		if j.key == "" {
			continue
		}
		sig := "job " + j.key
		if n := j.str("name"); n != "" {
			sig += ": " + n
		}
		if ro := j.get("runs-on"); ro != nil {
			var rs []string
			for _, s := range ro.scalars() {
				rs = append(rs, s.val)
			}
			sig += "  runs-on " + strings.Join(rs, ", ")
		}
		if u := j.str("uses"); u != "" {
			sig += "  uses " + u
		}
		job := d.add(decl{parent: wf, name: j.key, kind: graph.KindFunction, sub: "job", line: j.line, col: j.col, end: j.end, sig: sig})
		d.anchor(job, graph.AnchorJob, j.key, graph.RelDefines, j.line, j.col)
		for _, n := range j.get("needs").scalars() {
			d.anchor(job, graph.AnchorJob, n.val, graph.RelUses, n.line, valCol(d, n))
		}
		if c := j.get("container"); c != nil {
			if c.val != "" {
				d.image(job, c)
			} else {
				d.image(job, c.get("image"))
			}
		}
		for _, s := range j.get("services").children() {
			d.image(job, s.get("image"))
		}
		if u := j.get("uses"); u != nil {
			d.file(job, "/"+strings.TrimPrefix(u.val, "./"), u.line, valCol(d, u)) // a reusable workflow of this repository
		}
		for i, s := range j.get("steps").items() {
			step(d, job, s, i)
		}
	}
}

// step records one step of a GitHub Actions job.
func step(d *doc, job string, s *node, i int) {
	name := s.str("name")
	uses, run := s.get("uses"), s.get("run")
	sig := "step"
	if name != "" {
		sig += " " + name + ":"
	}
	switch {
	case uses != nil:
		sig += " uses " + uses.val
	case run != nil:
		first, _, _ := strings.Cut(strings.TrimSpace(run.text()), "\n")
		sig += " run " + first
	}
	if name == "" {
		switch {
		case s.str("id") != "":
			name = s.str("id")
		case uses != nil:
			name = uses.val
		case run != nil:
			name, _, _ = strings.Cut(strings.TrimSpace(run.text()), "\n")
		}
	}
	if name == "" {
		name = "step " + strconv.Itoa(i+1)
	}
	sym := d.add(decl{parent: job, name: name, kind: graph.KindFunction, sub: "step", line: s.line, col: nameCol(d, s.get("name"), name), end: s.end, sig: sig})
	if uses != nil {
		switch u := uses.val; {
		case strings.HasPrefix(u, "docker://"):
			if imageRef(strings.TrimPrefix(u, "docker://")) {
				d.anchor(sym, graph.AnchorImage, strings.TrimPrefix(u, "docker://"), graph.RelUses, uses.line, valCol(d, uses)+len("docker://"))
			}
		case strings.HasPrefix(u, "./"):
			d.file(sym, "/"+strings.TrimPrefix(u, "./"), uses.line, valCol(d, uses)) // a local action
		}
	}
	d.commands(sym, run)
}

// gitlabCI reads a GitLab CI configuration: its stages, its default image, and each job (a job
// anchor it defines; the jobs it needs, extends or depends on used) with its stage, image,
// services and the command lines of its scripts (the files they run by path linked). Hidden jobs
// (.name) are templates. The variables it sets and reads are the envconfig extractor's.
func gitlabCI(d *doc, r *node) {
	reserved := map[string]bool{"stages": true, "variables": true, "include": true, "default": true, "workflow": true,
		"image": true, "services": true, "before_script": true, "after_script": true, "cache": true, "spec": true}
	if st := r.get("stages"); st != nil {
		var names []string
		for _, s := range st.scalars() {
			names = append(names, s.val)
		}
		d.add(decl{name: "stages", kind: graph.KindProperty, sub: "stages", line: st.line, col: st.col, end: st.end, sig: "stages " + strings.Join(names, ", ")})
	}
	if img := r.get("image"); img != nil {
		gitlabImage(d, "", img)
	}
	if def := r.get("default"); def != nil {
		sym := d.add(decl{name: "default", kind: graph.KindModule, sub: "default", line: def.line, col: def.col, end: def.end, sig: "default"})
		gitlabImage(d, sym, def.get("image"))
		for _, k := range []string{"before_script", "after_script"} {
			d.commands(sym, def.get(k))
		}
	}
	for _, j := range r.kids {
		if j.key == "" || reserved[j.key] || j.val != "" || len(j.kids) == 0 {
			continue
		}
		sub := "job"
		if strings.HasPrefix(j.key, ".") {
			sub = "template"
		}
		sig := sub + " " + j.key
		if st := j.str("stage"); st != "" {
			sig += "  stage " + st
		}
		job := d.add(decl{name: j.key, kind: graph.KindFunction, sub: sub, line: j.line, col: j.col, end: j.end, sig: sig})
		d.anchor(job, graph.AnchorJob, j.key, graph.RelDefines, j.line, j.col)
		for _, k := range []string{"needs", "extends", "dependencies"} {
			n := j.get(k)
			for _, x := range n.scalars() {
				d.anchor(job, graph.AnchorJob, x.val, graph.RelUses, x.line, valCol(d, x))
			}
			for _, it := range n.items() {
				if x := it.get("job"); x != nil {
					d.anchor(job, graph.AnchorJob, x.val, graph.RelUses, x.line, valCol(d, x))
				}
			}
		}
		gitlabImage(d, job, j.get("image"))
		for _, s := range j.get("services").items() {
			if s.val != "" {
				gitlabImage(d, job, s)
			} else {
				gitlabImage(d, job, s.get("name"))
			}
		}
		for _, k := range []string{"before_script", "script", "after_script"} {
			d.commands(job, j.get(k))
		}
	}
}

// gitlabImage records an image GitLab names as a string or as a map with a name.
func gitlabImage(d *doc, parent string, n *node) {
	if n == nil {
		return
	}
	if n.val == "" {
		n = n.get("name")
	}
	d.image(parent, n)
}

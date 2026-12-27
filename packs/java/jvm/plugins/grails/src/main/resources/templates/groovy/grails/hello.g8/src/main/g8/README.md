# $name$

Grails 8 REST application (GORM + Hibernate 7, H2, Groovy) built with JumpKick's
`[java.grails]` plugin. Scaffolded from the JumpKick `groovy/grails/hello` template.

```bash
jk build
jk run       # REST API on :8080
curl -s localhost:8080/note
```

`jk run` uses Grails' development environment. The jar and the image of `jk image` start in
production, whose database is in memory until the variable `JDBC_URL` names one that lasts
(`jdbc:h2:file:/data/app`, say, on a volume the container's user may write).

`[java.grails] version` pins the `grails-bom` release exactly; `"^8"` takes the newest 8.x
at each resolve instead. `groovy` pins the line that BOM manages. The `grails-bom` manages all `org.apache.grails`
dependency versions.

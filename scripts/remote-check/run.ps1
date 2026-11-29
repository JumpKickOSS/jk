# The Windows side of scripts/remote-check.sh. Everything it writes is under -Scratch.
param([string]$Scratch, [string]$Stages, [string]$GoArchive = "", [string]$Run = "")
$ErrorActionPreference = "Continue"
Set-Location $Scratch
foreach ($d in "logs", "src", "home", "tmp", "gopath", "gocache") { New-Item -ItemType Directory -Force $d | Out-Null }
tar -C src -xf src.tar
tar -xf seed.tar
if ($GoArchive -ne "") {
    tar -xf $GoArchive
    $env:GOROOT = "$Scratch\go"
    $env:PATH = "$Scratch\go\bin;$env:PATH"
}
# The JDK the Java stage gives the tests: JAVA_HOME, else the java on PATH.
if (-not $env:JAVA_HOME) {
    $j = Get-Command java -ErrorAction SilentlyContinue
    if ($j) { $env:JAVA_HOME = Split-Path (Split-Path $j.Source) }
}
$h = "$Scratch\home"
$env:USERPROFILE = $h; $env:HOME = $h
$env:APPDATA = "$h\AppData\Roaming"; $env:LOCALAPPDATA = "$h\AppData\Local"
New-Item -ItemType Directory -Force $env:APPDATA, $env:LOCALAPPDATA | Out-Null
$env:TEMP = "$Scratch\tmp"; $env:TMP = "$Scratch\tmp"
$env:GOPATH = "$Scratch\gopath"; $env:GOMODCACHE = "$Scratch\gopath\pkg\mod"; $env:GOCACHE = "$Scratch\gocache"
$env:GOFLAGS = "-modcacherw"; $env:GOTOOLCHAIN = "local"; $env:GOTELEMETRY = "off"
$env:JK_HOME = "$Scratch\seed\home"; $env:JK_STORE_DIR = "$Scratch\seed\home\store"; $env:JK_M2_LOCAL = "$Scratch\seed\m2"
# For a rerun by hand: ssh <host> '. <scratch>\env.ps1; cd <scratch>\src; go test ...'
Get-ChildItem Env: | Where-Object { $_.Name -match '^(USERPROFILE|HOME|APPDATA|LOCALAPPDATA|TEMP|TMP|GO.*|JK_.*|JAVA_HOME|PATH)$' } |
    ForEach-Object { "`$env:$($_.Name) = '$($_.Value -replace "'", "''")'" } | Out-File -Encoding ascii "$Scratch\env.ps1"
Set-Location "$Scratch\src"
$summary = "$Scratch\logs\summary.txt"
function Load { (Get-CimInstance Win32_Processor | Measure-Object -Property LoadPercentage -Average).Average }
$os = Get-CimInstance Win32_OperatingSystem
$cpu = (Get-CimInstance Win32_Processor | Select-Object -First 1).Name
@("host: Windows $($os.Version) $env:PROCESSOR_ARCHITECTURE; $(go version)",
  "cpu: $cpu, $([math]::Round($os.TotalVisibleMemorySize/1MB)) GiB",
  "load: cpu $(Load)%",
  "java: $env:JAVA_HOME") | Out-File -Encoding ascii $summary
$script:rc = 0
function Step([string]$name, [string]$cmd) {
    $t0 = Get-Date
    cmd /c "$cmd > `"$Scratch\logs\$name.log`" 2>&1"
    $r = $LASTEXITCODE
    $secs = [int]((Get-Date) - $t0).TotalSeconds
    $res = if ($r -eq 0) { "ok" } else { "FAIL"; $script:rc = 1 }
    ("{0,-6} {1,-4} {2,4}s  cpu {3}%" -f $name, $res, $secs, (Load)) | Out-File -Append -Encoding ascii $summary
    Select-String -Path "$Scratch\logs\$name.log" -Pattern '^(--- FAIL|FAIL|panic:)' |
        Select-Object -First 40 | ForEach-Object { "    " + $_.Line } | Out-File -Append -Encoding ascii $summary
}
# Every module's dependencies, nested ones too (the spikes): the e2e children run with
# GOPROXY=off and read this module cache.
Get-ChildItem -Recurse -Filter go.mod | Where-Object { $_.FullName -notmatch '\\testdata\\' } | ForEach-Object {
    Push-Location $_.DirectoryName; cmd /c "go mod download >> `"$Scratch\logs\download.log`" 2>&1"; Pop-Location
}
$filter = if ($Run -ne "") { "-run `"$Run`"" } else { "" }
foreach ($s in $Stages.Split(",")) {
    switch ($s) {
        "build" { Step build "go build ./..." }
        "vet" { Step vet "go vet ./..." }
        "short" { Step short "go test -short -count=1 ./..." }
        "e2e" { Step e2e "go test -count=1 -timeout 40m $filter ./e2e" }
        "java" {
            if (-not (Test-Path "$Scratch\javapack.tar")) { "java: no pack sent" | Out-File -Append -Encoding ascii $summary; continue }
            tar -C "$Scratch\src" -xf "$Scratch\javapack.tar"
            go build -o packs\java\bin\jk-manifest-rewrite.exe ./packs/java/cmd/jk-manifest-rewrite
            Step java "go test -count=1 -timeout 40m ./packs/java/..."
            $jr = if ($Run -ne "") { $Run } else { "Java" }
            # Online into the private stores: the language tests' compilers need packages the
            # fixture seed does not carry.
            $env:JK_E2E_NETWORK = "1"
            Step javae2e "go test -count=1 -timeout 40m -run `"$jr`" ./e2e"
            Remove-Item Env:JK_E2E_NETWORK
        }
        "bench" {
            if (Test-Path "$Scratch\javapack.tar") {
                tar -C "$Scratch\src" -xf "$Scratch\javapack.tar"
                go build -o packs\java\bin\jk-manifest-rewrite.exe ./packs/java/cmd/jk-manifest-rewrite
            }
            $env:JK_E2E_PORTSBENCH = "1"
            Step bench "go test -count=1 -timeout 30m -run TestPortsBench -v ./e2e"
            Remove-Item Env:JK_E2E_PORTSBENCH
        }
        default { "unknown stage $s" | Out-File -Append -Encoding ascii $summary }
    }
}
exit $script:rc

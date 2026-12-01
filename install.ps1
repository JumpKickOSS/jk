# jk installer for Windows (and for PowerShell 7 on Linux and macOS): the Go jk, jkd and the
# packs, into $env:JK_HOME (default ~\.jk).
#
#   irm https://jumpkick.build/install.ps1 | iex
#
# Environment: JK_HOME, JK_VERSION, JK_RELEASES_URL, JK_RELEASE_KEYS (base64 ed25519 public keys,
# comma separated), as install.sh; JK_INSTALL_PLATFORM=<os>/<arch> installs another platform's
# build (windows/arm64 on an x64 machine, or into a folder shared with one); JK_INSTALL_WITH=java
# also installs the Java pack's files now (otherwise jk fetches them the first time a Java project
# needs them; `jk pack install java` does it later). The layout is
# docs/design/release.md's: LATEST and SHA256SUMS are signed (ed25519) and checked with an OpenSSL 3
# (on PATH, else Git for Windows'; PowerShell has no ed25519) before anything they name is used; the
# archive is checked against SHA256SUMS. Nothing is installed when a check fails.
#
# Tested by e2e/install_test.go under PowerShell 7 on Linux, for both the .zip and the .tar.gz
# archives; Windows PowerShell 5.1 parses it (the syntax is 5.1's) but has not run it here.

$BuiltinKeys = 'SLhL+yeSmwEhZepcDRlzya3sit/601IlmIub0KTfni4='  # the key 0.70.0 and later are signed with

function Install-Jk {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'  # Invoke-WebRequest is many times slower with the bar
    if ($PSVersionTable.PSVersion.Major -lt 6) {
        # Windows PowerShell 5.1 offers TLS 1.0 by default.
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    }
    $onWindows = ($PSVersionTable.PSVersion.Major -lt 6) -or $IsWindows
    $home_ = if ($env:JK_HOME) { $env:JK_HOME } else { Join-Path $HOME '.jk' }
    $base = if ($env:JK_RELEASES_URL) { $env:JK_RELEASES_URL.TrimEnd('/') } else { 'https://jumpkick.build/releases' }
    $keys = @(("$($env:JK_RELEASE_KEYS),$BuiltinKeys" -split '[,\s]+') | Where-Object { $_ })
    if ($keys.Count -eq 0) { throw 'jk install: no release key is trusted: set JK_RELEASE_KEYS' }
    if ($env:JK_INSTALL_PLATFORM) {
        $os, $arch = $env:JK_INSTALL_PLATFORM -split '/', 2
        if (-not $arch) { throw "jk install: JK_INSTALL_PLATFORM=$($env:JK_INSTALL_PLATFORM): want <os>/<arch>" }
    } else {
        $os = if ($onWindows) { 'windows' } elseif ($IsMacOS) { 'darwin' } else { 'linux' }
        $cpu = try { [string][Runtime.InteropServices.RuntimeInformation]::OSArchitecture } catch { $env:PROCESSOR_ARCHITECTURE }
        $arch = switch -regex ($cpu) { '^(X64|AMD64)$' { 'amd64' } '^(Arm64|ARM64)$' { 'arm64' } default { throw "jk install: no build for $cpu" } }
    }
    $ext = if ($os -eq 'windows') { '.zip' } else { '.tar.gz' }
    $exe = if ($os -eq 'windows') { '.exe' } else { '' }

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("jk-install-" + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        function Get-File($rel, $out) {
            try { Invoke-WebRequest -UseBasicParsing -Uri "$base/$rel" -OutFile $out }
            catch { throw "jk install: cannot read $base/${rel}: $($_.Exception.Message)" }
        }
        # Test-Checks: $ssl verifies the signature sig (bytes) over file by the base64 key k.
        function Test-Checks($ssl, $file, [byte[]]$sig, $k) {
            # Windows PowerShell 5.1 turns a native command's stderr into an error record, which
            # 'Stop' makes fatal: openssl's complaint about a signature that does not verify (a
            # wrong key, a LibreSSL probed) must be a $false here, not the end of the install.
            $ErrorActionPreference = 'Continue'
            try { $raw = [Convert]::FromBase64String($k) } catch { return $false }
            $prefix = [byte[]](0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00)
            [IO.File]::WriteAllBytes((Join-Path $tmp 'sig.bin'), $sig)
            [IO.File]::WriteAllBytes((Join-Path $tmp 'pub.der'), [byte[]]($prefix + $raw))
            try { & $ssl pkeyutl -verify -pubin -keyform DER -inkey (Join-Path $tmp 'pub.der') -rawin -in $file -sigfile (Join-Path $tmp 'sig.bin') *> $null }
            catch { return $false }
            return ($LASTEXITCODE -eq 0)
        }
        # An openssl that verifies ed25519 (OpenSSL 3; PowerShell has no ed25519): the ones on
        # PATH, else Git for Windows' (Git\usr\bin and Git\mingw64\bin, which Git keeps off PATH),
        # found beside git.exe or under the program folders. Each is tried on RFC 8032's second
        # test vector (the message "r"), so a LibreSSL or an OpenSSL 1.1 is passed over.
        $probe = Join-Path $tmp 'probe'
        [IO.File]::WriteAllBytes($probe, [byte[]](0x72))
        $probeSig = [Convert]::FromBase64String('kqAJqfDUyrhyDoILX2QlQKKye1QWUD+Ps3YiI+vbadoIWsHkPhWZbkWPNhPQ8R2MOHsurrQwKu6wDSkWErsMAA==')
        $candidates = @()
        foreach ($c in @(Get-Command openssl.exe, openssl -All -CommandType Application -ErrorAction SilentlyContinue)) { $candidates += $c.Source }
        $gits = @()
        foreach ($g in @(Get-Command git.exe -All -CommandType Application -ErrorAction SilentlyContinue)) { $gits += Split-Path (Split-Path $g.Source) }
        foreach ($pf in @($env:ProgramFiles, ${env:ProgramFiles(x86)}, $(if ($env:LOCALAPPDATA) { Join-Path $env:LOCALAPPDATA 'Programs' }))) {
            if ($pf) { $gits += Join-Path $pf 'Git' }
        }
        foreach ($g in $gits) { $candidates += (Join-Path $g 'usr\bin\openssl.exe'), (Join-Path $g 'mingw64\bin\openssl.exe') }
        $openssl = $null
        foreach ($c in $candidates) {
            if ((Test-Path -PathType Leaf $c) -and (Test-Checks $c $probe $probeSig 'PUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw=')) { $openssl = $c; break }
        }
        if (-not $openssl) { throw 'jk install: no openssl here verifies ed25519 signatures: install Git for Windows (it ships OpenSSL 3) or OpenSSL 3, and run this again' }
        function Test-Signed($file, $sigFile) {
            try { $sig = [Convert]::FromBase64String((Get-Content -Raw $sigFile).Trim()) }
            catch { throw "jk install: $(Split-Path -Leaf $sigFile) is not base64" }
            foreach ($k in $keys) {
                if (Test-Checks $openssl $file $sig $k) { return }
            }
            throw "jk install: $(Split-Path -Leaf $file): the signature matches no trusted release key"
        }

        $version = $env:JK_VERSION
        if (-not $version) {
            Get-File 'latest/LATEST' (Join-Path $tmp 'LATEST')
            Get-File 'latest/LATEST.sig' (Join-Path $tmp 'LATEST.sig')
            Test-Signed (Join-Path $tmp 'LATEST') (Join-Path $tmp 'LATEST.sig')
            $m = Select-String -CaseSensitive -Path (Join-Path $tmp 'LATEST') -Pattern '^version ([0-9][0-9A-Za-z.+-]*)$'
            if (-not $m) { throw 'jk install: LATEST names no version' }
            $version = $m.Matches[0].Groups[1].Value
            # A signed LATEST can still be an old one (a stale cache, a mirror, a replay): one
            # issued before the newest this home accepted is refused, as jk self update refuses it.
            $im = Select-String -CaseSensitive -Path (Join-Path $tmp 'LATEST') -Pattern '^issued ([0-9]+)$'
            if (-not $im) { throw 'jk install: LATEST has no issued line' }
            $issued = [long]$im.Matches[0].Groups[1].Value
            $seen = [long]0
            $seenFile = Join-Path (Join-Path $home_ 'versions') 'latest-issued'
            if (Test-Path $seenFile) { $seen = [long]((Get-Content -Raw $seenFile) -replace '[^0-9]', '') }
            if ($issued -lt $seen) { throw "jk install: LATEST was issued at $issued, before the one this home already saw ($seen): a stale or replayed release index; refusing it (JK_VERSION=<version> installs a version by name)" }
        }
        $version = $version.TrimStart('v')
        $name = "jk-$version-$os-$arch$ext"
        Write-Host "jk install: installing jk $version ($os/$arch) into $home_"
        Get-File "$version/SHA256SUMS" (Join-Path $tmp 'SHA256SUMS')
        Get-File "$version/SHA256SUMS.sig" (Join-Path $tmp 'SHA256SUMS.sig')
        Test-Signed (Join-Path $tmp 'SHA256SUMS') (Join-Path $tmp 'SHA256SUMS.sig')
        $want = $null
        foreach ($line in Get-Content (Join-Path $tmp 'SHA256SUMS')) {
            if ($line -cmatch "^([0-9a-f]{64})  $([regex]::Escape($name))$") { $want = $Matches[1] }
        }
        if (-not $want) { throw "jk install: release $version has no build for $os/$arch" }
        $archive = Join-Path $tmp $name
        Get-File "$version/$name" $archive
        $got = (Get-FileHash -Algorithm SHA256 $archive).Hash.ToLowerInvariant()
        if ($got -ne $want) { throw "jk install: $name does not match SHA256SUMS" }

        $versions = Join-Path $home_ 'versions'
        $dest = Join-Path $versions $version
        $bin = Join-Path $home_ 'bin'
        New-Item -ItemType Directory -Force -Path $versions, $bin | Out-Null
        $part = "$dest.part"
        if (Test-Path $part) { Remove-Item -Recurse -Force $part }
        New-Item -ItemType Directory -Path $part | Out-Null
        if ($ext -eq '.zip') {
            Expand-Archive -Path $archive -DestinationPath $part
        } else {
            & tar -xzf $archive -C $part
            if ($LASTEXITCODE -ne 0) { throw "jk install: tar could not unpack $name" }
        }
        if (-not (Test-Path (Join-Path (Join-Path $part 'bin') "jk$exe"))) { throw "jk install: $name holds no bin/jk$exe" }
        if (Test-Path $dest) { Remove-Item -Recurse -Force $dest }
        Move-Item $part $dest
        # Copies, the running ones renamed aside: a jk in use keeps its file (Windows allows the
        # rename of a running executable, not its replacement).
        foreach ($f in Get-ChildItem (Join-Path $dest 'bin')) {
            $target = Join-Path $bin $f.Name
            Copy-Item $f.FullName "$target.new" -Force
            if (-not $onWindows) { & chmod 755 "$target.new" }
            if (Test-Path $target) { Move-Item -Force $target "$target.old" }
            Move-Item -Force "$target.new" $target
        }
        if (Test-Path (Join-Path $dest 'packs')) {
            $packs = Join-Path $home_ 'packs'
            if (Test-Path "$packs.new") { Remove-Item -Recurse -Force "$packs.new" }
            Copy-Item -Recurse (Join-Path $dest 'packs') "$packs.new"
            if (Test-Path $packs) { Remove-Item -Recurse -Force $packs }
            Move-Item "$packs.new" $packs
        }
        $currentFile = Join-Path $versions 'current'
        if (Test-Path $currentFile) {
            $cur = (Get-Content -Raw $currentFile).Trim()
            if ($cur -and $cur -ne $version) { Set-Content -NoNewline -Path (Join-Path $versions 'previous') -Value "$cur`n" }
        }
        Set-Content -NoNewline -Path $currentFile -Value "$version`n"
        if ($issued -and $issued -gt $seen) { Set-Content -NoNewline -Path (Join-Path $versions 'latest-issued') -Value "$issued`n" }
        Write-Host "jk install: installed jk $version"
        # The packs asked for now rather than on first use: each pack's archive, checked against
        # the signed SHA256SUMS here and against the digest its stub pins by jk pack install.
        foreach ($p in @(("$($env:JK_INSTALL_WITH)" -split '[,\s]+') | Where-Object { $_ })) {
            if ($env:JK_INSTALL_PLATFORM) { throw "jk install: JK_INSTALL_WITH installs packs with the installed jk, which runs on its own platform: run jk pack install $p there" }
            $pa = "jk-pack-$p-$version.tar.gz"
            $pwant = $null
            foreach ($line in Get-Content (Join-Path $tmp 'SHA256SUMS')) {
                if ($line -cmatch "^([0-9a-f]{64})  $([regex]::Escape($pa))$") { $pwant = $Matches[1] }
            }
            if (-not $pwant) { throw "jk install: release $version has no $pa" }
            Write-Host "jk install: fetching the $p pack ($pa)"
            Get-File "$version/$pa" (Join-Path $tmp $pa)
            if ((Get-FileHash -Algorithm SHA256 (Join-Path $tmp $pa)).Hash.ToLowerInvariant() -ne $pwant) { throw "jk install: $pa does not match SHA256SUMS" }
            $saved = $env:JK_HOME
            $env:JK_HOME = $home_
            try { & (Join-Path $bin "jk$exe") pack install $p --from (Join-Path $tmp $pa) } finally { $env:JK_HOME = $saved }
            if ($LASTEXITCODE -ne 0) { throw "jk install: jk pack install $p failed" }
        }
        $sep = [IO.Path]::PathSeparator
        if (-not (($env:PATH -split [regex]::Escape($sep)) -contains $bin)) {
            if ($onWindows) {
                Write-Host "jk install: add $bin to your PATH: [Environment]::SetEnvironmentVariable('Path', `"$bin;`" + [Environment]::GetEnvironmentVariable('Path', 'User'), 'User')"
            } else {
                Write-Host "jk install: add jk to your PATH: export PATH=`"$bin`:`$PATH`""
            }
        }
    } finally {
        Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
    }
}

Install-Jk

# jk installer for Windows (and for PowerShell 7 on Linux and macOS): the Go jk (client and daemon
# in one executable) and the packs, into $env:JK_HOME (default ~\.jk).
#
#   irm https://jumpkick.build/install.ps1 | iex
#
# Environment: JK_HOME, JK_VERSION, JK_RELEASES_URL, JK_RELEASE_KEYS (base64 ed25519 public keys,
# comma separated), as install.sh; JK_INSTALL_PLATFORM=<os>/<arch> installs another platform's
# build (windows/arm64 on an x64 machine, or into a folder shared with one); JK_INSTALL_WITH=java
# also installs the Java pack's files now (otherwise jk fetches them the first time a Java project
# needs them; `jk pack install java` does it later). The layout is
# docs/design/release.md's: LATEST and SHA256SUMS are signed (ed25519 SSH signatures, namespace
# jk-release) and checked with ssh-keygen (OpenSSH 8.0 or later: Windows' OpenSSH Client, else one
# on PATH, else Git for Windows') before anything they name is used; the archive is checked against
# SHA256SUMS. Nothing is installed when a check fails.
#
# Tested by e2e/install_test.go under PowerShell 7 on Linux, for both the .zip and the .tar.gz
# archives; run under Windows PowerShell 5.1 and pwsh 7 on Windows against a scratch site.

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
        # Get-SshPub: an OpenSSH ssh-ed25519 line for a base64 raw 32-byte key, or $null.
        # The wire form is string "ssh-ed25519" || string <32 bytes>, then base64.
        function Get-SshPub($k) {
            try { $raw = [Convert]::FromBase64String($k) } catch { return $null }
            if ($raw.Length -ne 32) { return $null }
            $wire = [byte[]](0, 0, 0, 11) + [Text.Encoding]::ASCII.GetBytes('ssh-ed25519') + [byte[]](0, 0, 0, 32) + $raw
            return 'ssh-ed25519 ' + [Convert]::ToBase64String($wire)
        }
        # Test-Checks: $ssh (ssh-keygen) verifies the SSH signature file over file by the base64 key k.
        # A native command is started directly: Windows PowerShell 5.1 turns stderr into an error
        # record, and its pipeline would re-encode the file before ssh-keygen hashed it. On Windows
        # ssh-keygen runs under cmd.exe, the file its stdin by < and its stderr NUL (as install.sh's
        # 2>/dev/null): the OpenSSH Client's copy (OpenSSH_for_Windows_9.5p2) never finishes reading
        # a piped stdin, and once it has logged an error (a signature that fails) to a stderr that
        # is a pipe it never goes on or exits. Git for Windows' copy does neither. A path holding %
        # (which cmd expands) takes the pipe, and the OpenSSH Client's copy then times out.
        function Test-Checks($ssh, $file, $sigFile, $k) {
            $ErrorActionPreference = 'Continue'
            $p = $null
            $fs = $null
            try {
                $pub = Get-SshPub $k
                if (-not $pub) { return $false }
                $allowed = Join-Path $tmp 'allowed'
                $utf8 = New-Object System.Text.UTF8Encoding $false
                [IO.File]::WriteAllText($allowed, "release@jumpkick.build namespaces=`"jk-release`" $pub`n", $utf8)
                $p = New-Object System.Diagnostics.Process
                $p.StartInfo.FileName = $ssh
                $p.StartInfo.UseShellExecute = $false
                $p.StartInfo.RedirectStandardInput = $true
                $p.StartInfo.RedirectStandardOutput = $true
                $p.StartInfo.RedirectStandardError = $true
                $p.StartInfo.CreateNoWindow = $true
                $byCmd = $onWindows -and -not ("$ssh$allowed$sigFile$file" -match '%')
                if ($byCmd) {
                    $p.StartInfo.FileName = if ($env:ComSpec) { $env:ComSpec } else { Join-Path $env:SystemRoot 'System32\cmd.exe' }
                    $p.StartInfo.Arguments = "/d /s /c `"`"$ssh`" -Y verify -f `"$allowed`" -I release@jumpkick.build -n jk-release -s `"$sigFile`" < `"$file`" 2>NUL`""
                } elseif ($PSVersionTable.PSVersion.Major -ge 6) {
                    foreach ($a in @('-Y', 'verify', '-f', $allowed, '-I', 'release@jumpkick.build', '-n', 'jk-release', '-s', $sigFile)) {
                        [void]$p.StartInfo.ArgumentList.Add($a)
                    }
                } else {
                    $p.StartInfo.Arguments = "-Y verify -f `"$allowed`" -I release@jumpkick.build -n jk-release -s `"$sigFile`""
                }
                if (-not $p.Start()) { return $false }
                $out = $p.StandardOutput.ReadToEndAsync()
                $err = $p.StandardError.ReadToEndAsync()
                if (-not $byCmd) {
                    $fs = [IO.File]::OpenRead($file)
                    $fs.CopyTo($p.StandardInput.BaseStream)
                }
                $p.StandardInput.Close()
                if (-not $p.WaitForExit(20000)) { return $false }
                $null = $out.Wait(5000)
                $null = $err.Wait(5000)
                return ($p.ExitCode -eq 0)
            } catch {
                return $false
            } finally {
                if ($fs) { try { $fs.Close() } catch {} }
                # Under cmd.exe, ssh-keygen is cmd's child: on a timeout the whole tree goes.
                if ($p) { try { if (-not $p.HasExited) { if ($byCmd) { & taskkill.exe /T /F /PID $p.Id *> $null }; if (-not $p.HasExited) { $p.Kill() } } } catch {} }
            }
        }
        # An ssh-keygen that verifies SSH signatures (OpenSSH 8.0 or later). Windows ships one
        # (the OpenSSH Client feature); Git for Windows ships another, off PATH. Each is tried on
        # a throwaway signature over the one byte "r".
        $probe = Join-Path $tmp 'probe'
        [IO.File]::WriteAllBytes($probe, [byte[]](0x72))
        $probePub = 'NpUN2+pjgcSreAb/AIlJjLVLvlgx4MhK2vI+r9BEnbA='
        $probeSig = 'U1NIU0lHAAAAAQAAADMAAAALc3NoLWVkMjU1MTkAAAAgNpUN2+pjgcSreAb/AIlJjLVLvlgx4MhK2vI+r9BEnbAAAAAKamstcmVsZWFzZQAAAAAAAAAGc2hhNTEyAAAAUwAAAAtzc2gtZWQyNTUxOQAAAECXMucBYnLH0I5hbsTQL044UUNkqrhnY10d/NuiNBzxV4R+xjKCE8kKqbYPOw9rr4mOw5l7zCzPT0FoxUL0iPQC'
        $probeFile = Join-Path $tmp 'probe.sig'
        $utf8 = New-Object System.Text.UTF8Encoding $false
        [IO.File]::WriteAllText($probeFile, "-----BEGIN SSH SIGNATURE-----`n$probeSig`n-----END SSH SIGNATURE-----`n", $utf8)
        $candidates = @()
        foreach ($c in @(Get-Command ssh-keygen.exe, ssh-keygen -All -CommandType Application -ErrorAction SilentlyContinue)) { if ($c.Source) { $candidates += $c.Source } }
        if ($env:SystemRoot) {
            $candidates += (Join-Path $env:SystemRoot 'System32\OpenSSH\ssh-keygen.exe')
            $candidates += (Join-Path $env:SystemRoot 'Sysnative\OpenSSH\ssh-keygen.exe')
        }
        $gits = @()
        foreach ($g in @(Get-Command git.exe -All -CommandType Application -ErrorAction SilentlyContinue)) { $gits += Split-Path (Split-Path $g.Source) }
        foreach ($pf in @($env:ProgramFiles, ${env:ProgramFiles(x86)}, $(if ($env:LOCALAPPDATA) { Join-Path $env:LOCALAPPDATA 'Programs' }))) {
            if ($pf) { $gits += Join-Path $pf 'Git' }
        }
        foreach ($g in $gits) { $candidates += (Join-Path $g 'usr\bin\ssh-keygen.exe') }
        $ssh = $null
        foreach ($c in $candidates) {
            if (($c) -and (Test-Path -PathType Leaf $c) -and (Test-Checks $c $probe $probeFile $probePub)) { $ssh = $c; break }
        }
        if (-not $ssh) { throw 'jk install: no ssh-keygen here verifies signatures (OpenSSH 8.0 or later): enable the OpenSSH Client Windows feature, or install Git for Windows, and run this again' }
        function Test-Signed($file, $sigFile) {
            $text = [IO.File]::ReadAllText($sigFile)
            if ($text -notmatch '(?m)^-----BEGIN SSH SIGNATURE-----') { throw "jk install: $(Split-Path -Leaf $sigFile) is not an SSH signature" }
            foreach ($k in $keys) {
                if (Test-Checks $ssh $file $sigFile $k) { return }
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
        $jkBin = Join-Path $bin "jk$exe"
        $jkxBin = Join-Path $bin "jkx$exe"
        if (Test-Path $jkBin) {
            if (Test-Path "$jkxBin.new") { Remove-Item -Force "$jkxBin.new" }
            $linked = $false
            if (-not $onWindows) {
                try {
                    & ln -s "jk$exe" "$jkxBin.new" 2>$null
                    if ($LASTEXITCODE -eq 0) { $linked = $true }
                } catch {}
                if (-not $linked) {
                    try {
                        & ln $jkBin "$jkxBin.new" 2>$null
                        if ($LASTEXITCODE -eq 0) { $linked = $true }
                    } catch {}
                }
            } else {
                try {
                    $null = New-Item -ItemType HardLink -Path "$jkxBin.new" -Target $jkBin -ErrorAction Stop
                    $linked = $true
                } catch {}
            }
            if (-not $linked) {
                Copy-Item $jkBin "$jkxBin.new" -Force
                if (-not $onWindows) { & chmod 755 "$jkxBin.new" }
            }
            if (-not $onWindows) {
                & mv -f "$jkxBin.new" $jkxBin
            } else {
                if (Test-Path $jkxBin) { Move-Item -Force $jkxBin "$jkxBin.old" }
                Move-Item -Force "$jkxBin.new" $jkxBin
            }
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

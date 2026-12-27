# jk installer for Windows (and for PowerShell 7 on Linux and macOS): the Go jk (client and daemon
# in one executable) and the packs, into $env:JK_HOME (default ~\.jk).
#
#   irm https://jumpkick.build/install.ps1 | iex
#
# Environment: JK_HOME, JK_VERSION, JK_RELEASES_URL, JK_RELEASE_KEYS (base64 ed25519 public keys,
# comma separated), as install.sh; JK_INSTALL_PLATFORM=<os>/<arch> installs another platform's
# build (windows/arm64 on an x64 machine, or into a folder shared with one); JK_INSTALL_WITH=java
# also installs the Java pack's files now (otherwise jk fetches them the first time a Java project
# needs them; `jk pack install java` does it later); JK_INSTALL_VIA names the package manager that
# runs this (nothing is said about PATH then). The layout is
# docs/design/release.md's: LATEST and SHA256SUMS are signed (ed25519 SSH signatures, namespace
# jk-release) and checked with ssh-keygen (OpenSSH 8.0 or later: Windows' OpenSSH Client, else one
# on PATH, else Git for Windows') before anything they name is used; the archive is checked against
# SHA256SUMS. Nothing is installed when a check fails.
#
# Tested by e2e/install_test.go under PowerShell 7 on Linux, for both the .zip and the .tar.gz
# archives; run under Windows PowerShell 5.1 and pwsh 7 on Windows against a scratch site.

$BuiltinKeys = 'SLhL+yeSmwEhZepcDRlzya3sit/601IlmIub0KTfni4='  # the key 0.70.0 and later are signed with

# Write-InstalledRecord writes the INSTALLED record of the tree unpacked in $Part from archive $Name
# of digest $Want: the files by path in ordinal (byte) order, the same bytes jk and install.sh's
# LC_ALL=C sort write (internal/release's TestInstalledRecordSameEverywhere runs this function alone).
function Write-InstalledRecord($Part, $Name, $Want) {
    $record = @("archive $Name $Want")
    $partFull = (Get-Item $Part).FullName.TrimEnd('\', '/')
    $rels = [Collections.Generic.List[string]]::new()
    foreach ($sub in 'bin', 'packs') {
        $root = Join-Path $partFull $sub
        if (-not (Test-Path $root)) { continue }
        # Hidden files too (-Force), links never: install.sh's find -type f, and jk's own walk.
        foreach ($f in Get-ChildItem -Recurse -File -Force $root | Where-Object { -not ($_.Attributes -band [IO.FileAttributes]::ReparsePoint) }) {
            $rels.Add($f.FullName.Substring($partFull.Length + 1).Replace('\', '/'))
        }
    }
    # FORM too: the form the version reads, held to the record as its binary is.
    if (Test-Path -PathType Leaf (Join-Path $partFull 'FORM')) { $rels.Add('FORM') }
    $rels.Sort([StringComparer]::Ordinal)
    foreach ($rel in $rels) {
        $record += "$((Get-FileHash -Algorithm SHA256 (Join-Path $partFull $rel)).Hash.ToLowerInvariant())  $rel"
    }
    [System.IO.File]::WriteAllText((Join-Path $Part 'INSTALLED'), (($record -join "`n") + "`n"))
}

# Stop-Tree ends process $p, which is still running, and what it started. A process id is used again
# once its process is gone, so a process names as its parent an id that is now another's: one older
# than the parent it names is not its child, and is left alone (taskkill.exe /T does not say it looks).
function Stop-Tree($p) {
    try { $all = @(Get-CimInstance Win32_Process -Property ProcessId, ParentProcessId, CreationDate -ErrorAction Stop) } catch { $all = @() }
    $below = @(Select-Tree $all $p.Id $p.StartTime)
    if (-not $p.HasExited) { $p.Kill() } # first, so that it starts no other
    foreach ($c in $below) {
        try {
            $q = [Diagnostics.Process]::GetProcessById($c.ProcessId)
            if ([Math]::Abs(($q.StartTime - $c.CreationDate).TotalSeconds) -lt 1) { $q.Kill() }
        } catch {} # gone meanwhile
    }
}

# Select-Tree is every process of $all below process $id, which began at $since.
function Select-Tree($all, $id, $since) {
    foreach ($c in $all) {
        if ($c.ParentProcessId -eq $id -and $c.ProcessId -ne $id -and $c.CreationDate -ge $since) {
            $c
            Select-Tree $all $c.ProcessId $c.CreationDate
        }
    }
}

# Move-IntoPlace puts directory $part where $dest is. What is there goes to $aside first, and comes
# back when $part cannot be moved (a scanner holding a file of it, say): a home keeps the version it had.
function Move-IntoPlace($part, $dest, $aside) {
    if (Test-Path -LiteralPath $dest) { Move-Item -LiteralPath $dest $aside -ErrorAction Stop }
    try {
        Move-Item -LiteralPath $part $dest -ErrorAction Stop
    } catch {
        if ((Test-Path -LiteralPath $aside) -and -not (Test-Path -LiteralPath $dest)) { Move-Item -LiteralPath $aside $dest }
        throw "jk install: cannot put $dest in place: $($_.Exception.Message)"
    }
    # Another run may have placed its own just before the move, which then went inside it: that one stays.
    foreach ($left in $aside, (Join-Path $dest (Split-Path -Leaf $part))) {
        if (Test-Path -LiteralPath $left) { Remove-Item -Recurse -Force -LiteralPath $left -ErrorAction SilentlyContinue }
    }
}

# The machine's processor. The type is asked of .NET's own assembly: by its name alone a Windows
# PowerShell 5.1 window finds PSReadLine's copy, which has no OSArchitecture and answers nothing.
# A .NET without the type (before 4.7.1) leaves what Windows says of the process.
function Get-HostCpu() {
    $type = [object].Assembly.GetType('System.Runtime.InteropServices.RuntimeInformation')
    $cpu = if ($type) { [string]$type.GetProperty('OSArchitecture').GetValue($null, $null) }
    if (-not $cpu) { $cpu = $env:PROCESSOR_ARCHITEW6432 }
    if (-not $cpu) { $cpu = $env:PROCESSOR_ARCHITECTURE }
    $cpu
}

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
    $hostOs = if ($onWindows) { 'windows' } elseif ($IsMacOS) { 'darwin' } else { 'linux' }
    $cpu = Get-HostCpu
    $hostArch = switch -regex ($cpu) { '^(X64|AMD64)$' { 'amd64' } '^(Arm64|ARM64)$' { 'arm64' } default { '' } }
    if ($env:JK_INSTALL_PLATFORM) {
        $os, $arch = $env:JK_INSTALL_PLATFORM -split '/', 2
        if (-not $arch) { throw "jk install: JK_INSTALL_PLATFORM=$($env:JK_INSTALL_PLATFORM): want <os>/<arch>" }
        if ($env:JK_INSTALL_WITH) { throw "jk install: JK_INSTALL_WITH installs packs with the installed jk, which runs on its own platform: run jk pack install there" }
    } else {
        if (-not $hostArch) { throw "jk install: no build for $cpu" }
        $os, $arch = $hostOs, $hostArch
    }
    $ext = if ($os -eq 'windows') { '.zip' } else { '.tar.gz' }
    $exe = if ($os -eq 'windows') { '.exe' } else { '' }

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("jk-install-" + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    $part = $null
    try {
        # A server that does not answer, or (where PowerShell can say so, 7.4 on) stops sending, ends
        # the install; it does not hang it.
        $limits = @{ TimeoutSec = 30 }
        if ((Get-Command Invoke-WebRequest).Parameters.ContainsKey('OperationTimeoutSeconds')) { $limits.OperationTimeoutSeconds = 30 }
        function Get-File($rel, $out) {
            try { Invoke-WebRequest -UseBasicParsing -Uri "$base/$rel" -OutFile $out @limits }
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
                # Under cmd.exe, ssh-keygen is cmd's child: on a timeout both go.
                if ($p) { try { if (-not $p.HasExited) { if ($byCmd) { Stop-Tree $p } else { $p.Kill() } } } catch {} }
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
        $part = "$dest.part-$PID" # a name of this run's own: two may install at once
        New-Item -ItemType Directory -Path $part | Out-Null
        if ($ext -eq '.zip') {
            Expand-Archive -Path $archive -DestinationPath $part
        } else {
            & tar -xzf $archive -C $part
            if ($LASTEXITCODE -ne 0) { throw "jk install: tar could not unpack $name" }
        }
        if (-not (Test-Path (Join-Path (Join-Path $part 'bin') "jk$exe"))) { throw "jk install: $name holds no bin/jk$exe" }
        # What was unpacked, for jk to check before it makes this version current again (a rollback).
        Write-InstalledRecord $part $name $want
        # The signed SHA256SUMS beside the record: jk checks the record against it, and it against a
        # release key, before it makes this version current (now or at a rollback).
        Copy-Item (Join-Path $tmp 'SHA256SUMS'), (Join-Path $tmp 'SHA256SUMS.sig') $part
        # One unpacked before from the same archive, its files unchanged, is kept (a daemon of that
        # version reads its packs there); anything else goes aside and the new one in.
        $same = (Test-Path (Join-Path $dest 'INSTALLED')) -and
            ([IO.File]::ReadAllText((Join-Path $dest 'INSTALLED')) -ceq [IO.File]::ReadAllText((Join-Path $part 'INSTALLED')))
        if ($same) {
            Remove-Item -Recurse -Force $part
        } else {
            Move-IntoPlace $part $dest "$dest.old-$PID"
        }
        if ($issued -and $issued -gt $seen) { Set-Content -NoNewline -Path (Join-Path $versions 'latest-issued') -Value "$issued`n" }
        if ("$os/$arch" -ne "$hostOs/$hostArch") {
            # Another platform's build cannot run here to make itself current: that machine's jk does.
            Write-Host "jk install: unpacked jk $version ($os/$arch) into $dest; on that machine, $(Join-Path (Join-Path $dest 'bin') "jk$exe") self activate $version makes it current"
            return
        }
        # The unpacked jk makes itself current as every activation of the home does: under the
        # home's lock, recorded first, so a kill at any point leaves a home the next jk finishes; a
        # record an interrupted activation left is superseded by this install. Started directly:
        # Windows PowerShell 5.1 turns a native command's stderr into an error record.
        $saved = $env:JK_HOME
        $env:JK_HOME = $home_
        try { & (Join-Path (Join-Path $dest 'bin') "jk$exe") self activate $version } finally { $env:JK_HOME = $saved }
        if ($LASTEXITCODE -ne 0) { throw "jk install: jk $version could not make itself current" }
        Write-Host "jk install: installed jk $version"
        # The packs asked for now rather than on first use: each pack's archive, checked against
        # the signed SHA256SUMS here and against the digest its stub pins by jk pack install.
        foreach ($p in @(("$($env:JK_INSTALL_WITH)" -split '[,\s]+') | Where-Object { $_ })) {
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
        # A package manager's jk is on PATH already, and runs this one.
        if (-not $env:JK_INSTALL_VIA -and -not (($env:PATH -split [regex]::Escape($sep)) -contains $bin)) {
            if ($onWindows) {
                Write-Host "jk install: add $bin to your PATH: [Environment]::SetEnvironmentVariable('Path', `"$bin;`" + [Environment]::GetEnvironmentVariable('Path', 'User'), 'User')"
            } else {
                Write-Host "jk install: add jk to your PATH: export PATH=`"$bin`:`$PATH`""
            }
        }
    } finally {
        Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
        if ($part -and (Test-Path $part)) { Remove-Item -Recurse -Force $part -ErrorAction SilentlyContinue }
    }
}

Install-Jk

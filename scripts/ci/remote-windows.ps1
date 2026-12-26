# The far side of scripts/ci/remote-windows.sh, run by Windows PowerShell in the run's own
# directory (-Dir), where remote-windows.sh unpacked the tree with a test binary in each unit package's
# directory, units.txt naming those packages, gomod\ the modules of go.mod, and bin\ holding jk.exe. Every process it starts
# has its environment inside -Dir. It prints each
# package's output whole between "=== PKG <pkg> rc=<n> wall=<s>s" and "=== END", one lane after the
# other ("=== LANE <lane>", "=== DONE <lane>"), and stops by PID whatever outlived its lane.
param([string]$Dir, [string]$Lanes, [string]$E2ERun, [string]$E2EParallel, [int]$UnitsParallel = 8, [string]$Priority = '')
$ErrorActionPreference = 'Continue'
Set-Location $Dir

# -Priority belownormal|idle: this session joins a job object limited to that priority class
# before it starts anything, so every process of the run (the test binaries, the daemons and
# compilers under them) is held there whatever it asks for; for a machine someone else is using.
# The job dies with this session. A priority that cannot be set stops the run: it was asked for.
if ($Priority) {
    $class = @{ belownormal = 0x4000; idle = 0x40 }[$Priority.ToLower()]
    if (-not $class) { Write-Output "=== PRIORITY '$Priority' is not belownormal or idle"; exit 2 }
    Add-Type -Namespace JkGate -Name Job -MemberDefinition @'
[StructLayout(LayoutKind.Sequential)] public struct Basic {
    public long PerProcessUserTimeLimit; public long PerJobUserTimeLimit; public uint LimitFlags;
    public UIntPtr MinimumWorkingSetSize; public UIntPtr MaximumWorkingSetSize;
    public uint ActiveProcessLimit; public UIntPtr Affinity; public uint PriorityClass; public uint SchedulingClass;
}
[DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)] public static extern IntPtr CreateJobObject(IntPtr attrs, string name);
[DllImport("kernel32.dll", SetLastError = true)] public static extern bool SetInformationJobObject(IntPtr job, int infoClass, ref Basic info, uint length);
[DllImport("kernel32.dll", SetLastError = true)] public static extern bool AssignProcessToJobObject(IntPtr job, IntPtr process);
[DllImport("kernel32.dll")] public static extern IntPtr GetCurrentProcess();
'@
    $info = New-Object 'JkGate.Job+Basic'
    $info.LimitFlags = 0x20 # JOB_OBJECT_LIMIT_PRIORITY_CLASS
    $info.PriorityClass = $class
    $job = [JkGate.Job]::CreateJobObject([IntPtr]::Zero, $null)
    $size = [Runtime.InteropServices.Marshal]::SizeOf($info)
    if ($job -eq [IntPtr]::Zero -or
        -not [JkGate.Job]::SetInformationJobObject($job, 2, [ref]$info, $size) -or # JobObjectBasicLimitInformation
        -not [JkGate.Job]::AssignProcessToJobObject($job, [JkGate.Job]::GetCurrentProcess())) {
        Write-Output "=== PRIORITY $Priority could not be set (error $([Runtime.InteropServices.Marshal]::GetLastWin32Error()))"
        exit 2
    }
    $self = Get-Process -Id $PID; $self.Refresh()
    Write-Output "=== PRIORITY $Priority by a job object (this session: $($self.PriorityClass))"
}

# No directory of an installed jk on PATH: a test must find the binaries it was given, or none.
$env:PATH = ($env:PATH -split ';' | Where-Object { $_ -and $_ -notmatch '\\\.jk\\' }) -join ';'
$env:JK_FORGE_CLI = '0'
$env:JK_SELF_UPDATE = 'never'
Remove-Item Env:JK_HOME, Env:JK_STORE_DIR, Env:JK_M2_LOCAL, Env:JK_E2E_NODE_SEED -ErrorAction SilentlyContinue
# The Node seed's npm cache and fixtures, when remote-windows.sh was given one.
if (Test-Path (Join-Path $Dir 'node-seed')) { $env:JK_E2E_NODE_SEED = Join-Path $Dir 'node-seed' }

# shortPath is dir (made, its name longer than 8.3 allows) spelled by its 8.3 short name, as a
# hosted runner's TEMP is (C:\Users\RUNNER~1\...): a test then holds every path jk prints, which
# names a directory by its real path, against the short one it was given. fsutil sets the name on
# this directory alone (it needs the elevation the ssh login has; nothing about the machine
# changes, and it works with the volume's own 8.3 names off). "" when no short name could be set.
# (A short name on a name 8.3 already allows, t as T~1, is no state Windows makes: Node's test
# reports then named files under it by the short name, and tests that pass on a runner failed.)
function shortPath([string]$dir) {
    New-Item -ItemType Directory -Force $dir | Out-Null
    $s = Join-Path (Split-Path $dir) 'TEMPOR~1'
    $null = fsutil file setshortname $dir 'TEMPOR~1' 2>&1
    if ($LASTEXITCODE -ne 0 -or -not (Test-Path $s)) { return '' }
    return $s
}

# privateEnv points every variable a test derives a home, a user directory or a temp directory
# from at a directory of its own under $Dir, named short: a socket path under TEMP has 108
# characters, as on a runner, whose TEMP is short (a test's temporary directory's real path, a
# socket's name under it included, came to 109 characters with $Dir's name 3 longer). TEMP and TMP are a short name's spelling of
# their directory when the machine can make one (shortPath).
$script:homes = 0
function privateEnv {
    $script:homes++
    $h = Join-Path $Dir ('{0:x}' -f $script:homes) # two characters up to 255: the path's length counts
    $user = Join-Path $h 'user'
    $tmp = Join-Path $h 'temporary'
    New-Item -ItemType Directory -Force (Join-Path $user 'AppData\Roaming'), (Join-Path $user 'AppData\Local'), $tmp | Out-Null
    $short = shortPath $tmp
    if ($short) { $script:temps = "a short name ($short)"; $tmp = $short }
    else { $script:temps = 'no short name: fsutil could not set one' }
    $env:JK_HOME = Join-Path $h 'jkhome'
    $env:HOME = $user
    $env:USERPROFILE = $user
    $env:APPDATA = Join-Path $user 'AppData\Roaming'
    $env:LOCALAPPDATA = Join-Path $user 'AppData\Local'
    $env:TEMP = $tmp
    $env:TMP = $tmp
}

# sweep stops, by PID, every process whose executable is inside $Dir (a daemon a test left).
function sweep {
    Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath -and $_.ExecutablePath.StartsWith($Dir + '\') } |
        ForEach-Object {
            Write-Output "=== stopping $($_.Name) pid $($_.ProcessId), left running"
            Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue
        }
}

# launch runs one test binary in its package's directory, its output (both streams) to a file.
function launch([string]$pkg, [string]$exe, [string]$testArgs) {
    $pdir = Join-Path $Dir ("tree\" + $pkg.Replace('/', '\'))
    $out = Join-Path $Dir ("out-" + $pkg.Replace('/', '-') + ".txt")
    privateEnv
    $p = Start-Process -FilePath cmd.exe -ArgumentList '/c', "`"`"$pdir\$exe`" $testArgs > `"$out`" 2>&1`"" `
        -WorkingDirectory $pdir -NoNewWindow -PassThru
    $null = $p.Handle # Windows PowerShell keeps no exit code for a process whose handle was never read
    [pscustomobject]@{ Pkg = $pkg; Proc = $p; Out = $out; Start = Get-Date }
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

# runPool runs the packages' test binaries in the order given, at most $width at a time (an ssh
# session's processes share one small desktop heap, past which a process fails to start with
# 0xC0000142), and prints each one's output as it ends. One still running after $each minutes, or
# at the lane's own deadline of $total minutes, is stopped with its children, by PID; a package
# the deadline left no time for is reported as not run. Neither has a 0 for its rc.
function runPool([string[]]$pkgs, [scriptblock]$start, [int]$width, [int]$each, [int]$total) {
    $deadline = (Get-Date).AddMinutes($total)
    $next = 0
    $live = @()
    while ($next -lt $pkgs.Count -or $live.Count -gt 0) {
        while ($next -lt $pkgs.Count -and $live.Count -lt $width -and (Get-Date) -lt $deadline) {
            $live += & $start $pkgs[$next]
            $next++
        }
        $still = @()
        foreach ($r in $live) {
            $rc = $null
            if (-not $r.Proc.HasExited) {
                $now = Get-Date
                if ($now -lt $deadline -and $now -lt $r.Start.AddMinutes($each)) { $still += $r; continue }
                Write-Output "=== $($r.Pkg) still running after $([int]($now - $r.Start).TotalMinutes) minutes: stopped"
                Stop-Tree $r.Proc
                $r.Proc.WaitForExit()
                $rc = 'stopped'
            }
            if ($null -eq $rc) { $rc = $r.Proc.ExitCode }
            $wall = [int]($r.Proc.ExitTime - $r.Start).TotalSeconds
            Write-Output "=== PKG $($r.Pkg) rc=$rc wall=$($wall)s"
            if (Test-Path $r.Out) { Get-Content $r.Out }
            Write-Output "=== END"
        }
        $live = $still
        if ((Get-Date) -ge $deadline) {
            for (; $next -lt $pkgs.Count; $next++) {
                Write-Output "=== PKG $($pkgs[$next]) rc=not-run wall=0s"
                Write-Output "the lane's $total minutes were over before it started"
                Write-Output "=== END"
            }
        }
        if ($live.Count -gt 0) { Start-Sleep -Milliseconds 100 }
    }
}

# tools names the go command and git the tests find, or their absence.
function tools {
    $go = if (Get-Command go.exe -ErrorAction SilentlyContinue) { (go.exe version) -replace '^go version ', '' } else { 'no go' }
    $git = if (Get-Command git.exe -ErrorAction SilentlyContinue) { (git.exe version) -replace ' version', '' } else { 'no git' }
    Write-Output "=== TOOLS $go, $git"
}

foreach ($lane in ($Lanes -split ' ')) {
    Write-Output "=== LANE $lane"
    if ($lane -eq 'units') {
        tools
        # The go command the tests run finds go.mod's modules where they were copied, and asks no
        # proxy for another.
        $env:GOMODCACHE = Join-Path $Dir 'gomod'
        $env:GOPROXY = 'off'
        $env:GOTOOLCHAIN = 'local'
        # As go test sets it: a test that reads the standard library's sources asks runtime.GOROOT,
        # which would answer with the building machine's directory.
        if (Get-Command go.exe -ErrorAction SilentlyContinue) { $env:GOROOT = go.exe env GOROOT }
        runPool @(Get-Content units.txt | Where-Object { $_ }) {
            param($pkg)
            launch $pkg ((Split-Path $pkg -Leaf) + '.test.exe') '-test.short -test.v -test.timeout 30m'
        } $UnitsParallel 17 45
    }
    elseif ($lane -eq 'e2e') {
        $env:JK_E2E_BIN = Join-Path $Dir 'bin'
        $env:JK_E2E_PARALLEL = $E2EParallel
        # A release a test builds links with four compiles at a time, not one per CPU (the desktop
        # heap, as above); the tests' own children get GOFLAGS from the harness.
        $env:GOFLAGS = '-p=4'
        runPool @('e2e') { param($pkg) launch $pkg 'e2e.test.exe' "-test.v -test.timeout 45m -test.run `"$E2ERun`"" } 1 30 30
    }
    sweep
    Write-Output "=== TEMP $script:temps"
    Write-Output "=== DONE $lane"
}

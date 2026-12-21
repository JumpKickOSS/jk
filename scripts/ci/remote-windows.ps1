# The far side of scripts/ci/remote-windows.sh, run by Windows PowerShell in the run's own
# directory (-Dir), where remote-windows.sh unpacked the tree with a test binary in each unit package's
# directory, units.txt naming those packages, and bin\ holding jk.exe. Every process it starts
# has its environment inside -Dir. It prints each
# package's output whole between "=== PKG <pkg> rc=<n> wall=<s>s" and "=== END", one lane after the
# other ("=== LANE <lane>", "=== DONE <lane>"), and stops by PID whatever outlived its lane.
param([string]$Dir, [string]$Lanes, [string]$E2ERun, [string]$E2EParallel, [string]$Priority = '')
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
    $h = Join-Path $Dir ([string]$script:homes)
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

# finish waits for each run (stopping it by PID past the deadline) and prints its output.
function finish($runs, [int]$minutes) {
    $deadline = (Get-Date).AddMinutes($minutes)
    foreach ($r in $runs) {
        $left = [int][Math]::Max(1000, ($deadline - (Get-Date)).TotalMilliseconds)
        if (-not $r.Proc.WaitForExit($left)) {
            Write-Output "=== $($r.Pkg) still running after $minutes minutes: stopped"
            Stop-Process -Id $r.Proc.Id -Force -ErrorAction SilentlyContinue
            $r.Proc.WaitForExit()
        }
        $wall = [int]($r.Proc.ExitTime - $r.Start).TotalSeconds
        Write-Output "=== PKG $($r.Pkg) rc=$($r.Proc.ExitCode) wall=$($wall)s"
        if (Test-Path $r.Out) { Get-Content $r.Out }
        Write-Output "=== END"
    }
}

foreach ($lane in ($Lanes -split ' ')) {
    Write-Output "=== LANE $lane"
    if ($lane -eq 'units') {
        $runs = @()
        foreach ($pkg in (Get-Content units.txt)) {
            if (-not $pkg) { continue }
            $exe = (Split-Path $pkg -Leaf) + '.test.exe'
            $runs += launch $pkg $exe '-test.short -test.v -test.timeout 15m'
        }
        finish $runs 20
    }
    elseif ($lane -eq 'e2e') {
        $env:JK_E2E_BIN = Join-Path $Dir 'bin'
        $env:JK_E2E_PARALLEL = $E2EParallel
        # A release a test builds links with four compiles at a time, not one per CPU (the desktop
        # heap, as above); the tests' own children get GOFLAGS from the harness.
        $env:GOFLAGS = '-p=4'
        $r = launch 'e2e' 'e2e.test.exe' "-test.v -test.timeout 25m -test.run `"$E2ERun`""
        Remove-Item Env:JK_E2E_BIN, Env:JK_E2E_PARALLEL, Env:GOFLAGS
        finish @($r) 30
    }
    sweep
    Write-Output "=== TEMP $script:temps"
    Write-Output "=== DONE $lane"
}

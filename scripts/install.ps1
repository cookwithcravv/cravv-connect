# Install cravv-connect and cravv-relay from a GitHub release, on Windows.
#
#   irm https://raw.githubusercontent.com/cookwithcravv/cravv-connect/main/scripts/install.ps1 | iex
#
# Works in Windows PowerShell 5.1 and PowerShell 7, without admin rights.
# Installs to %LOCALAPPDATA%\Programs\cravv-connect and adds that folder to
# your user PATH. The archive is checked against the release's SHA256SUMS
# before anything is installed. Run it again to update: a running daemon is
# stopped first and started again afterwards.
#
# Environment:
#   CRAVV_VERSION   release tag to install, for example v0.3.0 (default: the latest release)
#   CRAVV_REPO      GitHub repository, owner/name (default: cookwithcravv/cravv-connect)
#   CRAVV_BASE_URL  release URL, default https://github.com/$CRAVV_REPO/releases
#                   (it serves <base>/latest and <base>/download/<tag>/<file>);
#                   https only, or plain http on http://127.0.0.1 or http://localhost
#   LOCALAPPDATA    set by Windows; the programs go to Programs\cravv-connect in it
#   CRAVV_TEST_PATH_KEY  for this script's tests: the registry key whose Path value is
#                   changed instead of your real PATH. Only a key directly under
#                   HKEY_CURRENT_USER\Software\cravv-connect-test is accepted, and
#                   the script says so when it is used
#
# Everything is inside one block, so nothing leaks into your PowerShell session
# and an incomplete download of this script runs nothing. Errors are thrown:
# ending the process would close the window the script was pasted into.
& {
    Set-StrictMode -Version 2.0
    $ErrorActionPreference = 'Stop'
    # A warning must not end this script halfway, whatever the session says.
    $WarningPreference = 'Continue'

    function Say([string]$text) { Write-Host $text }
    function Die([string]$text) { throw "install.ps1: $text" }

    # Downloads use https only. Plain http is allowed for a release server on
    # this PC (tests, local mirrors), and never with a user part, which would
    # send the request to another host. Returns https, loopback or nothing.
    function Get-UrlKind([string]$url) {
        $uri = $null
        if ($url.Contains('@') -or -not [Uri]::TryCreate($url, [UriKind]::Absolute, [ref]$uri)) { return '' }
        if ($uri.Scheme -eq 'https' -and $uri.Host) { return 'https' }
        if ($uri.Scheme -eq 'http' -and @('127.0.0.1', 'localhost') -contains $uri.Host) { return 'loopback' }
        return ''
    }

    # Fetches $url and returns its final address and, unless $urlOnly, its
    # content. Redirects are followed here because the two PowerShells differ
    # in what they allow: each hop must be of the same kind as the first URL.
    # HttpWebRequest works the same in both and draws no progress bar, which
    # makes downloads very slow in 5.1.
    function Get-Url([string]$url, [string]$kind, [bool]$urlOnly) {
        $uri = [Uri]$url
        for ($hop = 0; $hop -le 10; $hop++) {
            if ((Get-UrlKind $uri.AbsoluteUri) -ne $kind) { throw "refused a redirect to $($uri.AbsoluteUri)" }
            $request = [Net.WebRequest]::Create($uri)
            $request.AllowAutoRedirect = $false
            $request.UserAgent = 'cravv-connect-install'
            if ($kind -eq 'loopback') { $request.Proxy = $null }
            $response = $request.GetResponse()
            try {
                if ([int]$response.StatusCode -ge 300) {
                    $location = $response.Headers['Location']
                    if (-not $location) { throw "unexpected answer $([int]$response.StatusCode)" }
                    $uri = New-Object Uri($uri, $location)
                    continue
                }
                $body = New-Object IO.MemoryStream
                if (-not $urlOnly) {
                    $stream = $response.GetResponseStream()
                    try { $stream.CopyTo($body) } finally { $stream.Dispose() }
                    if ($response.ContentLength -ge 0 -and $body.Length -ne $response.ContentLength) { throw 'the download is incomplete' }
                }
                return New-Object PSObject -Property @{ Url = $uri.AbsoluteUri; Body = $body }
            } finally {
                $response.Close()
            }
        }
        throw 'too many redirects'
    }

    function Get-File([string]$url, [string]$kind) {
        try { return (Get-Url $url $kind $false).Body } catch { Die "download failed: $url ($($_.Exception.GetBaseException().Message))" }
    }

    # Runs `<exe> daemon <verb>` and returns its exit code and output. What a
    # program writes to stderr must not count as an error of this script, and
    # the session's last exit code stays what it was.
    function Invoke-Daemon([string]$exe, [string]$verb) {
        $ErrorActionPreference = 'Continue'
        $PSNativeCommandUseErrorActionPreference = $false
        $before = Get-Variable -Name LASTEXITCODE -Scope Global -ValueOnly -ErrorAction SilentlyContinue
        try {
            $global:LASTEXITCODE = 0
            $lines = @(& $exe daemon $verb 2>&1 | ForEach-Object { "$_" })
            return New-Object PSObject -Property @{ Code = $global:LASTEXITCODE; Text = ($lines -join "`n") }
        } finally {
            $global:LASTEXITCODE = $before
        }
    }

    # Returns $path with short (8.3) names such as RUNNER~1 written out, so one
    # folder has one spelling. Only 5.1's own functions do that, so both
    # PowerShells ask Windows. A path that does not exist is returned as it is.
    function Get-LongPath([string]$path) {
        if (-not $path.Contains('~')) { return $path }
        try {
            $kernel32 = Add-Type -PassThru -Namespace CravvConnectInstall -Name Kernel32 -MemberDefinition @'
[DllImport("kernel32.dll", CharSet = CharSet.Unicode, ExactSpelling = true)]
public static extern uint GetLongPathNameW(string path, System.Text.StringBuilder buffer, uint size);
'@
            $buffer = New-Object Text.StringBuilder 32767
            $length = $kernel32::GetLongPathNameW($path, $buffer, 32767)
            if ($length -gt 0 -and $length -lt 32767) { return $buffer.ToString() }
        } catch { }
        return $path
    }

    # Adds $dir to the Path value of $keyName under HKEY_CURRENT_USER, once.
    # The value is read and written unexpanded and keeps its type, so entries
    # like %USERPROFILE%\bin stay as they are. Returns whether it was added.
    function Add-ToPath([string]$dir, [string]$keyName) {
        $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($keyName)
        if ($null -eq $key) { throw "cannot open HKEY_CURRENT_USER\$keyName" }
        try {
            $path = ''
            $type = [Microsoft.Win32.RegistryValueKind]::ExpandString
            if (@($key.GetValueNames()) -contains 'Path') {
                $type = $key.GetValueKind('Path')
                if (@('String', 'ExpandString') -notcontains "$type") { throw "the Path value has the type $type" }
                $path = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
            }
            foreach ($entry in $path.Split(';')) {
                $entry = [Environment]::ExpandEnvironmentVariables($entry.Trim().Trim('"')).TrimEnd('\')
                if ((Get-LongPath $entry) -eq $dir) { return $false }
            }
            if ($path -and -not $path.EndsWith(';')) { $path += ';' }
            $key.SetValue('Path', $path + $dir, $type)
        } finally {
            $key.Close()
        }
        return $true
    }

    if ($env:OS -ne 'Windows_NT') { Die 'this script is for Windows; on macOS and Linux use install.sh' }
    if ("$($ExecutionContext.SessionState.LanguageMode)" -ne 'FullLanguage') {
        Die 'PowerShell is restricted by a policy on this PC (constrained language mode); download the release by hand instead'
    }

    # A 32-bit PowerShell reports x86 and names the real processor in the first.
    $processor = $env:PROCESSOR_ARCHITEW6432
    if (-not $processor) { $processor = $env:PROCESSOR_ARCHITECTURE }
    switch ($processor) {
        'AMD64' { $arch = 'amd64' }
        'ARM64' { $arch = 'arm64' }
        default { Die "unsupported processor $processor (releases exist for amd64 and arm64)" }
    }

    # ; " and % have a meaning in PATH.
    if ("$env:LOCALAPPDATA" -notmatch '\A[A-Za-z]:\\[^;"%]+\z') { Die "LOCALAPPDATA is not a usable folder: $env:LOCALAPPDATA" }
    $dir = [IO.Path]::GetFullPath([IO.Path]::Combine((Get-LongPath $env:LOCALAPPDATA), 'Programs\cravv-connect'))

    $pathKey = 'Environment'
    if ($env:CRAVV_TEST_PATH_KEY) {
        $pathKey = $env:CRAVV_TEST_PATH_KEY
        if ($pathKey -notmatch '\ASoftware\\cravv-connect-test\\[A-Za-z0-9-]+\z') {
            Die "CRAVV_TEST_PATH_KEY must be a key directly under Software\cravv-connect-test: $pathKey"
        }
        Say "Test mode: HKEY_CURRENT_USER\$pathKey is changed instead of your PATH."
    }

    $repo = $env:CRAVV_REPO
    if (-not $repo) { $repo = 'cookwithcravv/cravv-connect' }
    $base = $env:CRAVV_BASE_URL
    if (-not $base) { $base = "https://github.com/$repo/releases" }
    $kind = Get-UrlKind $base
    if (-not $kind) { Die "CRAVV_BASE_URL must be an https URL (plain http only for http://127.0.0.1 or http://localhost): $base" }

    # 5.1 may still offer TLS 1.0. The setting belongs to the whole process, so
    # it is put back once the downloads are done.
    $oldProtocol = [Net.ServicePointManager]::SecurityProtocol
    [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    try {
        $tag = $env:CRAVV_VERSION
        if (-not $tag) {
            # The URL that <base>/latest redirects to ends in /tag/<tag>.
            try { $latest = (Get-Url "$base/latest" $kind $true).Url } catch { Die "cannot find the latest release at $base/latest ($($_.Exception.GetBaseException().Message))" }
            $at = $latest.LastIndexOf('/tag/')
            if ($at -lt 0) { Die "cannot find the latest release at $base/latest (no release yet?)" }
            $tag = $latest.Substring($at + 5)
        }
        if ($tag -cnotmatch '\Av[0-9][A-Za-z0-9.+-]*\z') { Die "not a release tag: $tag (expected something like v1.2.0)" }

        $name = "cravv-connect_$($tag.Substring(1))_windows_$arch"
        Say "Downloading cravv-connect $tag for windows/$arch..."
        $zip = Get-File "$base/download/$tag/$name.zip" $kind
        $sums = [Text.Encoding]::ASCII.GetString((Get-File "$base/download/$tag/SHA256SUMS" $kind).ToArray())
    } finally {
        [Net.ServicePointManager]::SecurityProtocol = $oldProtocol
    }

    $want = @()
    foreach ($line in $sums.Split("`n")) {
        $hash, $file = -split $line
        if ($file -ceq "$name.zip" -or $file -ceq "*$name.zip") { $want += $hash }
    }
    if ($want.Count -eq 0) { Die "SHA256SUMS has no entry for $name.zip" }
    $sha256 = [Security.Cryptography.SHA256]::Create()
    $got = [BitConverter]::ToString($sha256.ComputeHash($zip.ToArray())).Replace('-', '').ToLowerInvariant()
    if ($got -ne "$want") { Die "checksum mismatch for $name.zip (expected $want, got $got); nothing was installed" }

    # Session 0 is that of services and of SSH. Windows Hello cannot appear
    # there, so `daemon start` is refused, except with a home of its own.
    $session = [Diagnostics.Process]::GetCurrentProcess().SessionId
    $canStart = $session -ne 0 -or [bool]$env:CRAVV_HOME

    $programs = 'cravv-connect.exe', 'cravv-connect-background.exe', 'cravv-relay.exe'
    $main = [IO.Path]::Combine($dir, 'cravv-connect.exe')
    $id = [Guid]::NewGuid().ToString('N')
    $wasRunning = $false
    $statusUnknown = $false
    $swapping = $false
    $placed = @()
    $installed = $false
    $newDir = -not [IO.Directory]::Exists($dir)
    [void][IO.Directory]::CreateDirectory($dir)
    # One installer at a time: another one would remove this one's files. The
    # lock goes away with this process, however it ends.
    try {
        $lock = New-Object IO.FileStream([IO.Path]::Combine($dir, 'install.lock'), [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None, 4096, [IO.FileOptions]::DeleteOnClose)
    } catch {
        Die "cannot lock ${dir}. Is another install running? ($($_.Exception.GetBaseException().Message))"
    }
    try {
        try {
            $upgrade = [IO.File]::Exists($main)
            # Only the three programs are taken from the archive, by their exact
            # names, so no path in it can point elsewhere. They are written next to
            # their final place, and nothing is replaced until all three are there.
            Add-Type -AssemblyName System.IO.Compression
            $archive = New-Object IO.Compression.ZipArchive($zip)
            foreach ($program in $programs) {
                $entries = @($archive.Entries | Where-Object { $_.FullName -ceq "$name/$program" })
                if ($entries.Count -ne 1) { Die "the archive has no $program" }
                $from = $entries[0].Open()
                $to = [IO.File]::Create([IO.Path]::Combine($dir, "$program.$id.new"))
                try { $from.CopyTo($to) } finally { $to.Dispose(); $from.Dispose() }
            }

            $status = $null
            if ($upgrade) {
                try {
                    $status = Invoke-Daemon $main 'status'
                    $wasRunning = $status.Code -eq 0 -and $status.Text -match '(?m)^Daemon is running'
                    $statusUnknown = -not $wasRunning -and ($status.Code -ne 0 -or $status.Text -notmatch '(?m)^Daemon is not running')
                } catch {
                    $statusUnknown = $true
                }
            }
            # What cravv-connect says when a daemon runs but refuses this window
            # (install_ps1_test.go compares the words). That daemon would keep the
            # old program, and here it can be neither stopped nor started.
            $refusal = 'the daemon is running with other rights'
            $refused = 'the daemon runs with other rights than this window, so nothing was replaced. Run the update in a normal PowerShell window, not as administrator (or in the kind of window that started the daemon)'
            if ($statusUnknown -and $status -and $status.Text.Contains($refusal)) { Die $refused }
            if (-not $canStart -and ($wasRunning -or $statusUnknown)) {
                $state = 'the daemon is running'
                if ($statusUnknown) { $state = 'the daemon may be running' }
                # It was not stopped, so it is not started below either.
                $wasRunning = $false
                Die "$state, and Windows does not let it be started again from here (SSH or a service), so nothing was changed. Run the update at the PC itself"
            }
            if ($wasRunning) {
                Say 'Stopping the daemon...'
                $stop = Invoke-Daemon $main 'stop'
                if ($stop.Code -ne 0 -and $stop.Text.Contains($refusal)) {
                    $wasRunning = $false
                    Die $refused
                }
                if ($stop.Code -ne 0) { Die "the daemon did not stop, so nothing was replaced: $($stop.Text)" }
            } elseif ($statusUnknown) {
                # A failed status is no proof that no daemon runs: stop tells. If
                # that fails too, the update goes on, since it may be the repair,
                # and the person is told below.
                $stop = $null
                try {
                    $stop = Invoke-Daemon $main 'stop'
                    $wasRunning = $stop.Code -eq 0 -and $stop.Text -match '(?m)^Daemon stopped'
                    $statusUnknown = $stop.Code -ne 0
                } catch { }
                if ($statusUnknown -and $stop -and $stop.Text.Contains($refusal)) { Die $refused }
            }

            # Windows locks a running program but lets it be renamed: the old file
            # moves aside, and goes at the next update if it is still in use now.
            $swapping = $true
            try {
                foreach ($program in $programs) {
                    $target = [IO.Path]::Combine($dir, $program)
                    if ([IO.File]::Exists($target)) { [IO.File]::Move($target, "$target.$id.old") }
                    [IO.File]::Move("$target.$id.new", $target)
                    $placed += $program
                }
            } catch {
                Die "cannot replace the programs in $dir, so the previous ones are put back: $($_.Exception.GetBaseException().Message)"
            }
            $installed = $true
        } finally {
            # Also reached on Ctrl+C. Only what this run moved is moved back: a
            # program it did not put in place is never touched. When its old
            # file moved aside and there is a program again, this run placed it,
            # even if it was stopped before it could note that.
            if ($swapping -and -not $installed) {
                foreach ($program in $programs) {
                    $target = [IO.Path]::Combine($dir, $program)
                    $old = "$target.$id.old"
                    try {
                        if ($placed -contains $program -or ([IO.File]::Exists($old) -and [IO.File]::Exists($target))) { [IO.File]::Move($target, "$target.$id.new") }
                        if ([IO.File]::Exists($old)) { [IO.File]::Move($old, $target) }
                    } catch {
                        $where = ''
                        if ([IO.File]::Exists($old)) { $where = " Its previous version is $old" }
                        Write-Warning "Could not put back $target ($($_.Exception.GetBaseException().Message)).$where"
                    }
                }
            }
            # Leftovers of this run and of earlier ones. Files still in use stay.
            foreach ($file in [IO.Directory]::GetFiles($dir)) {
                if ([IO.Path]::GetFileName($file) -match '\Acravv-(connect|connect-background|relay)\.exe\.[0-9a-f]{32}\.(old|new)\z') {
                    # What could not be put back stays.
                    if (-not $installed -and $file.EndsWith(".$id.old")) { continue }
                    # An .old file whose program is missing is the only copy left.
                    if ($file.EndsWith('.old') -and -not [IO.File]::Exists($file.Substring(0, $file.Length - 37))) { continue }
                    try { [IO.File]::Delete($file) } catch { }
                }
            }
            if ($wasRunning) {
                Say 'Starting the daemon again...'
                $problem = ''
                try {
                    $start = Invoke-Daemon $main 'start'
                    if ($start.Code -ne 0) { $problem = $start.Text }
                } catch {
                    $problem = $_.Exception.GetBaseException().Message
                }
                if ($problem) { Write-Warning "The daemon did not start again. Run: cravv-connect daemon start`n$problem" }
            }
        }
    } finally {
        $lock.Dispose()
        # Fails, as it should, when the folder is not empty.
        if ($newDir -and -not $installed) { try { [IO.Directory]::Delete($dir) } catch { } }
    }

    Say "Installed cravv-connect $tag and cravv-relay to $dir."
    try {
        if (Add-ToPath $dir $pathKey) {
            # Setting or removing any user variable through .NET tells running
            # programs that the environment changed. This one never exists.
            try { [Environment]::SetEnvironmentVariable('CRAVV_CONNECT_PATH_CHANGED', [NullString]::Value, 'User') } catch { }
            Say ''
            Say 'Added that folder to your PATH. Terminals and VS Code windows that are already'
            Say 'open keep the old PATH: close and reopen them.'
        }
        # This window can use the programs right away.
        if ("$env:Path".Split(';') -notcontains $dir) { $env:Path = "$env:Path".TrimEnd(';') + ';' + $dir }
    } catch {
        Write-Warning "Could not add $dir to your PATH: $($_.Exception.GetBaseException().Message). Add it yourself under Settings, `"Edit environment variables for your account`"."
    }
    if ($statusUnknown) {
        Say ''
        Say 'Could not tell whether the daemon runs. To be sure it uses the new version:'
        Say '  cravv-connect daemon stop; cravv-connect daemon start'
    }
    if ($upgrade) {
        Say ''
        Say 'Claude Code chats that are open keep the old version until you restart them.'
    } else {
        Say ''
        Say 'Next, on the first machine:  cravv-connect setup'
        Say 'On every other machine:      cravv-connect setup --join <code>'
        if (-not $canStart) {
            Say ''
            Say 'cravv-connect setup must be run at the PC itself: Windows Hello cannot ask you'
            Say 'over SSH.'
        }
    }
}

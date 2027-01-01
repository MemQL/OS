# Installs MemQL Cockpit for the person who runs it, and adds this computer to their
# fleet. It is for Windows, and runs in the PowerShell that comes with it. The
# instance that serves this script has filled in its own address and the checksums
# of the programs it hands out.
#
# Everything is one block, and the last line runs it: a download that breaks off in
# the middle does nothing. It needs no administrator, it changes nothing outside
# .memql-cockpit in the person's own folder, and running it again does no harm.
& {
    $ErrorActionPreference = 'Stop'
    # PowerShell's own bar makes a download many times slower.
    $ProgressPreference = 'SilentlyContinue'
    # A newer PowerShell takes a program that ends with 1 for an error of its own.
    $PSNativeCommandUseErrorActionPreference = $false
    $origin = '@ORIGIN@'
    $site = $origin.Substring(8)
    $sums = @{ amd64 = '@windows-amd64@'; arm64 = '@windows-arm64@' }

    # What a person can do something about is said in words for them. This script runs
    # in their own window, so it never ends with exit, which would close it.
    function Stop-Here([string] $says) { throw "memql:$says Nothing was installed." }
    function Get-Sum([string] $file) { (Get-FileHash -Algorithm SHA256 -LiteralPath $file).Hash.ToLowerInvariant() }

    # What nobody expected goes into the instance's log, and the person gets the
    # reference to it. It says nothing of where their files are.
    function Send-Trouble([string] $detail) {
        $detail = $detail.Replace($env:USERPROFILE, 'HOME') -replace '[^A-Za-z0-9 .,:;/\\_()=+-]+', ' '
        $detail = $detail.Substring(0, [Math]::Min(600, $detail.Length))
        $report = @{ step = 'script'; system = 'windows'; version = '@VERSION@'; detail = "windows-${processor}: $detail" }
        try {
            $answer = Invoke-RestMethod -Method Post -Uri "$origin/fleet/v1/trouble" -ContentType 'application/json' -TimeoutSec 20 -Body ($report | ConvertTo-Json -Compress)
            if ("$($answer.reference)" -match '^ERR-[0-9a-f]{32}$') { return $answer.reference }
        } catch { }
        return ''
    }

    $processor = ''
    $work = ''
    try {
        if ($env:OS -ne 'Windows_NT') { Stop-Here 'This is not Windows. Run the command that the Fleet page shows for your system.' }
        $build = [int] (Get-ItemProperty -Path 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion').CurrentBuildNumber
        if ($build -lt 19045) { Stop-Here 'MemQL Cockpit needs Windows 11, or Windows 10 22H2.' }
        # A PowerShell for Intel takes a computer with ARM for one of its own, so this is
        # asked of Windows itself.
        $processor = "$((Get-ItemProperty -Path 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Environment').PROCESSOR_ARCHITECTURE)".ToLowerInvariant()
        if (-not $sums.ContainsKey($processor)) { Stop-Here 'MemQL Cockpit needs a 64-bit processor from Intel, AMD or ARM.' }
        if ("$(whoami.exe /groups)" -match 'S-1-16-(12288|16384)') { Stop-Here 'Open PowerShell without "Run as administrator", and run the command there.' }

        $folder = Join-Path $env:USERPROFILE '.memql-cockpit'
        $bin = Join-Path $folder 'bin'
        $program = Join-Path $bin 'memql-cockpit.exe'
        $does = ('connect', $origin) + $args
        if ($args.Count -and $args[0] -eq 'remove') {
            $does = $args
            if (-not (Test-Path -LiteralPath $folder)) {
                Write-Host 'MemQL Cockpit is not on this computer. There is nothing to remove.'
                return
            }
        }
        if ((Test-Path -LiteralPath $program) -and (Get-Sum $program) -eq $sums[$processor]) {
            Write-Host 'MemQL Cockpit is installed already.'
        } else {
            $work = Join-Path $folder (".download." + [Guid]::NewGuid().ToString('N').Substring(0, 8))
            try {
                $null = New-Item -ItemType Directory -Force -Path $bin
                $null = New-Item -ItemType Directory -Force -Path $work
            } catch { Stop-Here "This cannot write to $folder." }
            Write-Host "Getting MemQL Cockpit from $site"
            $new = Join-Path $work 'memql-cockpit.exe'
            try {
                Invoke-WebRequest -UseBasicParsing -Uri "$origin/fleet/cockpit/program/windows-$processor" -OutFile $new -TimeoutSec 900
            } catch { Stop-Here 'The download did not arrive. Wait a minute and run the command again.' }
            if (-not (Test-Path -LiteralPath $new)) { Stop-Here 'The download was taken away as soon as it arrived, by whatever looks for harmful programs on this computer. Ask whoever looks after it to allow MemQL Cockpit.' }
            if ((Get-Sum $new) -ne $sums[$processor]) { Stop-Here "The download is not the program that $site announced. Run the command again." }

            # A program that does not start here is found before the old one is gone.
            $started = $false
            try {
                $null = & $new help
                $started = $LASTEXITCODE -eq 0
                $why = "it ended with $LASTEXITCODE"
            } catch { $why = "$($_.Exception.Message)" }
            if (-not $started) {
                $guard = "$((Get-ItemProperty -Path 'HKLM:\SYSTEM\CurrentControlSet\Control\CI\Policy' -ErrorAction SilentlyContinue).VerifiedAndReputablePolicyState)"
                if ($guard -eq '1') {
                    Stop-Here "Smart App Control, a protection of Windows, does not let MemQL Cockpit start, because it does not know it. Ask whoever looks after this computer what to do about it. It is in Windows Security, under App & browser control."
                }
                throw $why
            }

            # One that runs cannot be replaced, but it can be moved away.
            Get-ChildItem -LiteralPath $bin -Filter '*.old.exe' | Remove-Item -Force -ErrorAction SilentlyContinue
            if (Test-Path -LiteralPath $program) {
                Move-Item -LiteralPath $program -Destination (Join-Path $bin ([Guid]::NewGuid().ToString('N').Substring(0, 8) + '.old.exe'))
            }
            Move-Item -LiteralPath $new -Destination $program
            Write-Host 'Installed in .memql-cockpit in your own folder, for you only.'
        }
        Write-Host ''
        & $program $does
    } catch {
        $said = "$($_.Exception.Message)"
        if ($said.StartsWith('memql:')) {
            Write-Host $said.Substring(6)
        } else {
            $reference = Send-Trouble $said
            Write-Host 'Something went wrong on this computer. Nothing was installed.'
            if ($reference) {
                Write-Host "Contact an administrator of $site with this reference:"
                Write-Host "  $reference"
            } else {
                Write-Host "$site could not be told of it. Run the command again in a while."
            }
        }
    } finally {
        if ($work) { Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue }
    }
} @args

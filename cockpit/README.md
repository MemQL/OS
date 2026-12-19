# MemQL Cockpit for Apple Silicon

This minimal local build puts the Fleet client inside the macOS menu app. It does not install a second login job. It has no legacy session, screen capture, shell, tool dispatch, update or download controls.

Build with `make cockpit-test`. The local ad hoc signature is tied to this build. Keep a backup of the signed app before upgrading. Keychain access may require confirmation after a new build. The app expects Apple Silicon, a Homebrew Ollama installation, and the exact recommended 4B model already on disk. It starts a loopback runtime as a child with cloud features and external network access disabled. The host's other runtimes and their preferences are left alone.

Start with the signed app's `Contents/MacOS/MemQLCockpit --check-model` for a structured local test. Pair once using `--pair` and a bare HTTPS interface origin. The owner tool must supply one eight-character invitation on a private pipe after the readiness message. Never put the code in an argument, file, log or environment. This build permits battery use. It stores only the device key in Keychain. Check that the machine is private on the instance. Revoke any device whose setup failed after redemption.

Use the app with no arguments for the menu. Pause persists through restart. Quitting disconnects this worker. The local profile lives under Library/Application Support/MemQL/Cockpit/Inference. Revoke the device at the instance before retiring a Mac. Restoring an earlier menu does not revoke the device.

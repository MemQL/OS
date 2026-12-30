# Independent recovery verification

Run this verifier only on the dedicated recovery host. Feed it operator-controlled policy and an independently mounted repository. Signing and recovery credentials come from separate inherited pipes. Never package the verifier or signing authority into workstation media. Tests use in-memory keys and disposable data. Build with `make backup-verifier`.

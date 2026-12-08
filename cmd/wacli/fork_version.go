package main

// forkVersion is better-wa-cli's own version (semver). Fork releases are
// tagged bwa-v<forkVersion>: plain v-tags belong to upstream wacli.
const forkVersion = "0.3.0"

// displayVersion names the fork, its version and the upstream wacli it is
// built on, e.g. "better-wa-cli 0.3.0 (wacli 0.26.1)".
func displayVersion() string {
	return "better-wa-cli " + forkVersion + " (wacli " + effectiveVersion() + ")"
}

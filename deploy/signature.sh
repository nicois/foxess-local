#!/usr/bin/env bash
# Sourced by publish.sh (RELEASING.md): the signature step. The key
# holder may sign as soon as dist/ is built — while CI still builds the
# draft — or after the prompt; either way the signature is checked as it
# lands, acknowledged once, and one that does not verify is discarded
# (emptied in place) and asked for again rather than failing the release.
#
# SIG_VERIFY: the verifier, given the dist directory (default
# deploy/verify-release.sh). SIG_SETTLE: seconds before a second look at
# a signature that fails (minisign may still be writing it; default 2).

SIG_SEEN=""

# sig_state DIST: none (no signature yet), ok (it verifies against this
# build) or bad.
sig_state() {
	local dist="$1" verify="${SIG_VERIFY:-bash deploy/verify-release.sh}"
	if [ ! -s "$dist/SHA256SUMS.minisig" ]; then
		echo none
		return
	fi
	# shellcheck disable=SC2086 # SIG_VERIFY may carry its interpreter
	if $verify "$dist" >/dev/null 2>&1; then
		echo ok
		return
	fi
	sleep "${SIG_SETTLE:-2}"
	# shellcheck disable=SC2086
	if $verify "$dist" >/dev/null 2>&1; then
		echo ok
	else
		echo bad
	fi
}

# sig_poll DIST VERSION: true once a verified signature is in place
# (announced the first time); a bad one is discarded with a request to
# sign again.
sig_poll() {
	local dist="$1" version="$2"
	case "$(sig_state "$dist")" in
	ok)
		if [ -z "$SIG_SEEN" ]; then
			echo "    signature received: it verifies against this build"
			SIG_SEEN=1
		fi
		return 0
		;;
	bad)
		# emptied in place: the file keeps the mode the signer writes through
		: >"$dist/SHA256SUMS.minisig"
		SIG_SEEN=""
		echo "    $dist/SHA256SUMS.minisig does not verify against this build (signed another dist?): discarded."
		echo "    Sign again: make sign VERSION=$version"
		return 1
		;;
	esac
	return 1
}

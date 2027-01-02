#!/usr/bin/env bats
# A version that stands in two places is the same in both.

@test "the image is published with the versions that the tests use" {
  cd "$BATS_TEST_DIRNAME/../.github/workflows"
  versions() { sed -n 's/.*uses: \([^.][^ ]*@[^ ]*\).*/\1/p' "$1" | sort --unique; }
  [ -n "$(versions publish.yml)" ]
  [ "$(versions publish.yml)" = "$(versions tests.yml)" ]
}

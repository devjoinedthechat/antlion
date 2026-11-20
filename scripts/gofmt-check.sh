#!/bin/sh
# Fail when any Go file is not gofmt-clean, and say which.
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
  echo "gofmt needed:"
  echo "$unformatted"
  exit 1
fi

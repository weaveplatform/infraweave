# Reduces golangci-lint's findings on this module to "file call", so
# expected.txt names each banned call without depending on line numbers or
# messages. A line the expression does not match passes through whole and
# fails the diff.
s|^([^:]+):[0-9]+:[0-9]+: use of `([^`]+)` forbidden .*\(forbidigo\)$|\1 \2|

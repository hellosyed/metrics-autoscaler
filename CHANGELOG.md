# Changelog

Notable changes are listed here, in the style of [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Nothing has been released yet.

## [Unreleased]

### Added

- Scaling of one Deployment by one Prometheus query, through the scale subresource.
- Tolerance, bounds, a scale-down window and rate limits, in one pure function.
- No scaling on a missing, stale or partial metric.
- Dry run, metrics and a liveness probe.
- A simulation that shows what each rule is worth.
- An end-to-end test on kind.

[Unreleased]: https://github.com/hellosyed/metrics-autoscaler/commits/main

# AGY telemetry

Only the server normalizes telemetry. The client forwards the native body and
status. Every allowed telemetry request has an API Key, selected credential/version,
account transport, attempt and safe upstream status observation. No sink or
synthetic successful response exists. Errors on telemetry routes retain upstream
status/content; diagnostics do not store that content. Credential auth is added
only to CloudCode trajectory, never to play/log.

Policy `agy-device-v1` derives a stable pseudonymous device identifier from the
server credential ID and policy namespace. Its profile identity is recorded in
attempts and safe observations. OS/arch are the service's GOOS/GOARCH; OS version
and runtime are `service`, local path is `/service/workspace`. There is currently
one fixed policy, not a user configurable arbitrary rewrite or real manufacturer
model mapping. Credential changes invalidate active request versions at the shared attempt lease fence.

The protobuf schema rules are derived from the official embedded `FileDescriptorProto`
in the native Antigravity `language_server` binary. JSON trajectory
metadata is a Struct in the official CloudCode `RecordTrajectoryAnalyticsRequest`;
we inspect only metadata and its `runtimeEnvironment`/`runtime_environment` object.
The trajectory itself is never rewritten.

| Schema path / field | Rule |
| --- | --- |
| LogRequest.log_source2 | Exactly one2747 selects Jetski. Other source stays unchanged. Duplicate/mixed values reject. |
| LogRequest.log_events3 / LogEvent.source_extension6 | Traverse the known nested messages; event_time_ms1 retained. |
| JetskiTelemetryExtension.os18, arch19, host_identifier34 | Set service OS/arch/stable credential device. |
| JetskiTelemetryExtension.analytics_event_metadata6 | Traverse AnalyticsEventMetadata. |
| AnalyticsEventMetadata.extra2 → ExtraMetadata.key1/value2 | Rewrite only named known device strings, retain unknown keys/values without logging them. |
| AnalyticsEventMetadata.runtime_environment4 | RuntimeEnvironment.host1→device; absolute binary2→service path; os5→service OS; environment_type6→service runtime. identity_type7/cohorts3/4 retained. |
| ide_name16/ide_version17/outer_app_version31, session/consent/experiments | Retain; never infer a device identity from these. |
| JSON metadata.* / metadata.runtime.* | Named device/OS/arch/runtime/local path strings only; all other fields retained. |

Recognized names ignore underscores/case within these specific metadata/extra
scopes: os/operatingSystem/osType; osVersion/osMajorVersion/osFullVersion;
arch/architecture/hardware/cpuArchitecture; machineId/deviceId/deviceFingerprint/
installationId/antigravityIdeInstallationId/hostIdentifier/hostName/computerName/
machineName/host; runtime/environmentType; cwd/workingDirectory/homeDir/
homeDirectory/extensionPath/executablePath/installPath/configDir/configDirectory/
binary. No global recursive replacement exists. JSON recognized device fields
must be strings. Unknown fields may still contain device data; support does not
claim those are normalized. Unknown protobuf length-delimited values are opaque,
not recursively decoded under an invented schema.

Known singular fields reject duplicates/wrong wire. Repeated log events/extras
remain repeated. Unknown varint/fixed32/fixed64/bytes/groups are preserved and
validated for bounds. Wire6/7, mismatched groups, overflows, truncated values,
invalid JSON/gzip or encoding fail before dispatch. Bodies and gzip expansions
are bounded to1MiB, groups32 deep, JSON64 deep, protobuf100000 fields/message.

Safe observation records only policy/profile, known schema path or numeric field
path, number/wire/length, known/unknown counts and omitted count. Unknown JSON
keys appear as `?`, never their names or values. The first128 structural entries
are retained. No payload, prompt, unknown string, compressed/base64 content,
query, authorization, token, email or upstream error text enters this schema.
The raw native App diagnostic stream is discarded; isolated native logs/caches
live only within the private run and are removed on exit. Gateway request/usage
APIs expose safe counts/billing metadata and profile version, not content.

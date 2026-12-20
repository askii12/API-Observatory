# ADR-0024: Tag-based notification routing

- Status: Accepted
- Date: 2026-12-21

Decided with the project owner:
- A channel has a list of tags; an empty list receives every incident, as today.
- A channel receives an incident when its monitor has any of the channel's tags.
- Only tags route; incident kinds do not.
- Each notification is routed when it is queued, by the tags at that moment.

## Context

Every enabled channel receives every incident (ADR-0004). With one team that is fine. With several, the payments team's Slack channel also receives the search team's outages, and people start muting the channel, which defeats the alerts.

Monitors have tags since ADR-0022, such as `team:payments` or `env:prod`. They are internal labels that filter the monitor list. They are also a natural routing key: the team that owns a monitor already tags it.

Notifications are queued in three places, all as `INSERT ... SELECT` over enabled channels:
- incidents the probe recorder opens or resolves (`down`);
- incidents the rule loop opens or resolves (SLO burn, latency, TLS);
- reminders (ADR-0023).

## Decision

### 1. Tags on the channel

A notification channel has `tags`: 0 to 10 tags, with the same rules as monitor tags (ADR-0022): lower-case letters, digits and `-_.:/`, 1 to 32 characters, stored sorted without duplicates. Existing channels get an empty list, so nothing changes until an admin sets tags.

### 2. Matching

A channel receives an incident's notifications when:
- its `tags` are empty, or
- the incident's monitor has at least one of them.

So a channel tagged `team:payments, team:billing` receives incidents of monitors with either tag. In SQL: `cardinality(c.tags) = 0 OR c.tags && m.tags`.

This is OR, while the monitor list filter `?tag=` is AND (ADR-0022). The filter narrows a list someone is looking at; a channel collects what a team owns, and a team usually owns several groups of monitors.

All incident kinds route the same way. A channel that only wants `down` incidents is a separate decision.

### 3. When routing happens

Each notification is routed when it is queued, with the monitor's and channels' tags at that moment. If a monitor's tags change while an incident is open, its `resolved` notification and reminders go to the channels that match then, which may differ from the ones that got `opened`.

The alternative, remembering who got `opened`, needs another table or depends on outbox rows that retention deletes. A tag change during an incident is rare and is a deliberate admin action, so the simple rule wins.

### 4. Delivery and test

Already queued notifications are not touched by a tag change. The test endpoint (`POST /api/v1/notification-channels/{id}/test`) sends to the channel regardless of tags, as it tests the channel, not the routing.

### 5. No silent black hole

If no channel matches, an incident is not delivered anywhere, the same as today with no channels. To keep this visible:
- the dashboard's channel form suggests existing monitor tags, so a typo is less likely;
- the channel list shows each channel's tags, or "All incidents";
- the worker already logs how many notifications each incident queued; 0 with channels configured is the signal.

### 6. API

- `NotificationChannel` gains `tags` (always an array).
- Create and update accept `tags`; on update an omitted field keeps its current value and `[]` clears it, like the other optional fields.
- An invalid tag or more than 10 is a `400`.
- The audit log records the change through its field list (ADR-0020); nothing new there.

## Delivery plan

One change:
- migration `00021`: `notification_channels.tags TEXT[] NOT NULL DEFAULT '{}'` with the tag-format and count checks;
- domain and storage for channel tags;
- the three queueing queries join the monitor and filter channels;
- API field and validation;
- OpenAPI;
- dashboard: tags field with suggestions in the channel form, tags in the channel list;
- docs.

## Consequences

- **Each team can get only its own incidents** without a separate Observatory.
- **A monitor without tags reaches only channels without tags.** Teams that move to routing must tag their monitors, and an untagged monitor goes to the catch-all channels, if any.
- **A tag typo routes nothing.** Mitigated by suggestions in the form; there is no validation against existing monitor tags, because a channel may be set up before its monitors.
- **Tags now carry meaning beyond the dashboard.** Renaming a monitor tag can change who is alerted; the audit log shows who changed it.

## Alternatives considered

- **AND matching**, like the list filter. Precise, but a team with two products would need two channels pointing at the same Slack webhook.
- **Routing rules** (a separate table of tag, kind and channel). Most flexible, but a small rule engine to build, explain and debug; tags on the channel cover the common case.
- **Kinds on the channel too.** Useful for "only outages to the pager", but a separate need; it can be added later without changing tag routing.
- **Channels on the monitor** (a monitor lists its channels). Simple for few monitors, but every new monitor must be wired by hand and teams cannot own their routing.
- **Routing `resolved` to where `opened` went.** Consistent per incident, at the cost of storing that list; see section 3.

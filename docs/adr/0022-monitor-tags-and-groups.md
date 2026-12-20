# ADR-0022: Monitor tags and groups

- Status: Accepted
- Date: 2026-12-20

Decided with the project owner:
- A monitor has a list of tags for filtering and one optional group for the status page; both are plain monitor fields.
- `GET /api/v1/monitors?tag=a&tag=b` returns monitors that have every listed tag.
- Tags are internal: they never reach the public status page. The group does.

## Context

The monitor list is flat. With dozens of monitors an admin cannot answer "what does the payments team own?" or "which production checks are down?" without reading every name, and naming conventions like `prod-payments-api` are the only way to encode it.

The public status page lists public monitors in no defined order: the query has no `ORDER BY`. Visitors of a page with many services want them grouped the way they think of the product, such as "API", "Dashboard", "Webhooks".

These are two different needs. Tags answer internal questions (team, environment, tier), and an admin may want several per monitor. A status page group is how the public sees a service, and one service belongs to one place on the page. Mixing them would publish internal labels or force public names onto internal ones.

## Decision

### 1. Tags

A monitor has `tags`, a list of up to 10 strings.

| Rule | Limit |
| --- | --- |
| Tag | 1–32 characters: lower-case ASCII letters, digits and `-`, `_`, `.`, `:`, `/`; starting with a letter or digit |
| List | At most 10, unique; returned sorted |

Lower case only, so `Prod` and `prod` cannot become two tags; the API rejects upper case rather than folding it, as it rejects other invalid input. `:` and `/` allow `team:payments` or `env/prod` without the API giving them meaning.

There is no tag entity and no CRUD: a tag exists while some monitor has it. `GET /api/v1/monitor-tags` lists the tags in use with their monitor counts, for the dashboard's filter.

### 2. Filter

`GET /api/v1/monitors?tag=a&tag=b` returns the monitors that have every listed tag (AND); without `tag` it returns all, as now. At most 10 `tag` parameters; an invalid tag is a `400`, as it can never match. AND narrows a long list, which is what a filter is for; "either" is two requests.

### 3. Group

A monitor has `status_group`, an optional string of 1–60 characters (Unicode, trimmed; blank means none), like `public_name`. It is shown on the public status page only.

- **The status page** returns `group` with each monitor (`null` when none) and orders monitors by group, groups first by name, ungrouped monitors last, then by display name. The response stays a flat list, so existing clients keep working; the page draws a heading where the group changes.
- **Private monitors** may have a group; it has no effect until they are public.
- The overall status and incidents are unchanged: groups only arrange.

There is no ordering field for groups. Alphabetical order covers the common case; manual order would need a group entity, see "Alternatives".

### 4. API and storage

- Columns `monitors.tags TEXT[] NOT NULL DEFAULT '{}'` with a GIN index for the filter, and `monitors.status_group TEXT`. Database checks bound the count and lengths; the API validates the rest.
- Create and update take both fields. On update an omitted field keeps the current value; `[]` or `null` clears tags, `null` or blank clears the group, as for other optional fields.
- Both are readable by `viewer` keys, like the rest of a monitor, and listed in the audit log as `tags` and `status_group` when they change (ADR-0020).
- Notifications, webhooks and AI summaries do not carry tags. Routing alerts by tag is a separate decision.

### 5. Dashboard

- The monitor form edits tags (a comma-separated field, validated as the API does) and the status page group.
- The monitor list shows each monitor's tags and filters by them: clicking a tag adds it to the filter, kept in the URL (`?tag=team:payments`) so a filtered list can be shared.
- The public status page shows group headings.

## Delivery plan

One change:
- migration `00019`;
- domain validation;
- repository: columns, filter, tag counts, status page order and group;
- API: fields, filter, `GET /api/v1/monitor-tags`, audit fields;
- OpenAPI;
- dashboard: form, list filter, status page headings;
- docs.

## Consequences

- **Admins can slice monitors by team, environment or tier** without naming conventions, in the API and the dashboard.
- **The status page gets a stable order,** grouped when groups are set. A page without groups is now sorted by display name, which is a visible change but fixes the undefined order.
- **Internal labels stay internal.** Making a monitor public publishes its group and display name, never its tags.
- **No tag management:** renaming a tag means updating each monitor that has it.

## Alternatives considered

- **Groups as an entity** with CRUD, a public name and a position. Manual ordering and group descriptions, at the cost of a table, endpoints, a page and deletion rules. It can replace `status_group` later by creating a group per distinct value.
- **Tags as key-value labels** (`team=payments`). More structure for filters like `team=*`, but more rules, and the `key:value` convention gives most of it within plain tags.
- **Groups derived from a tag** such as `group:API`. One field fewer, but tags would then decide what the public sees, the coupling this decision avoids.
- **OR filter.** Useful to merge lists, but filters are mostly used to narrow; it can come later as a separate parameter.

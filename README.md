
conveyor
========

Steemit API

Additional docs may be found here:
- [docs/Conveyor.md](./docs/Conveyor.md)
- [docs/Conveyor.html](./docs/Conveyor.html)
- [user-data/README.md](./user-data/README.md)


Database schema
---------------

User data and tags live in three PostgreSQL tables: `users`, `tags` and
`usertags`. Their layout is the one Sequelize created for the original
TypeScript version (`src/database.ts` on the `legacy` branch), and the Go
version treats it as the contract: column names are camelCase
(`"createdAt"`, `"updatedAt"`, `"deletedAt"`) and string columns are
`VARCHAR(255)`.

On start the service only creates tables that do not exist yet. It never
alters existing ones — `gorm.AutoMigrate` is deliberately not used (see the
notes in `internal/models/models.go`) — so schema changes ship as explicit
migrations.

Go builds that include #46 create and use singular tables (`user`, `tag`,
`usertag`) instead. Upgrading such a deployment to this version switches it
to `users` / `tags` / `usertags`; rows written to the singular tables are not
moved automatically. If the database has them, merge them once, after the
upgrade and while writes are paused:

```sql
DO $$
DECLARE n int;
BEGIN
    -- Fail before anything is written if the marker cannot be applied cleanly.
    SELECT count(*) INTO n
      FROM "user" s
     WHERE NOT EXISTS (SELECT 1 FROM "users" u WHERE u."account" = s."account")
       AND EXISTS (SELECT 1 FROM "users" o WHERE o."email" = s."email")
       AND (length(s."email") + length('__issue67') > 255
            OR EXISTS (SELECT 1 FROM "users" o WHERE o."email" = s."email" || '__issue67')
            OR EXISTS (SELECT 1 FROM "user" b
                        WHERE b."email" = s."email" || '__issue67' AND b."account" <> s."account"));
    IF n > 0 THEN
        RAISE EXCEPTION '% account(s) cannot be merged: the address with __issue67 appended would be too long or not unique', n;
    END IF;
END $$;

INSERT INTO "users" ("account", "email", "phone", "createdAt", "updatedAt")
SELECT s."account",
       CASE WHEN s."email" IS NULL THEN NULL
            WHEN EXISTS (SELECT 1 FROM "users" o WHERE o."email" = s."email")
                 THEN s."email" || '__issue67'
            ELSE s."email" END,
       CASE WHEN s."phone" IS NULL THEN NULL
            WHEN EXISTS (SELECT 1 FROM "users" o WHERE o."phone" = s."phone") THEN NULL
            ELSE s."phone" END,
       now(), now()
  FROM "user" s
 WHERE NOT EXISTS (SELECT 1 FROM "users" u WHERE u."account" = s."account");

INSERT INTO "tags" ("name", "description", "createdAt", "updatedAt")
SELECT "name", "description", now(), now() FROM "tag" ON CONFLICT DO NOTHING;

INSERT INTO "usertags" ("uid", "tag", "memo", "deletedAt", "createdAt", "updatedAt")
SELECT s."uid", s."tag", s."memo", s."deleted_at", s."created_at", s."created_at"
  FROM "usertag" s
 WHERE NOT EXISTS (
   SELECT 1 FROM "usertags" t
    WHERE t."uid" = s."uid" AND t."tag" = s."tag" AND t."deletedAt" IS NOT DISTINCT FROM s."deleted_at"
 );
```

The statements are idempotent and can be rerun. `usertags.id` is not carried
over: the sequence assigns it, because ids from the singular table collide
with legacy ones.

No account is silently dropped. Accounts are selected with `NOT EXISTS`, so
an account that is already in `users` is skipped and nothing else is. The
legacy row keeps its address: an account from `user` whose e-mail address
collides with it is stored with the marker `__issue67` appended, so the value
stays unique, is recognisable as a marked record and remains traceable to the
original address. A colliding phone number is stored as NULL. The `DO` block
makes the whole merge fail before anything is written when the marker could
not be applied cleanly — the marked address would be longer than
`VARCHAR(255)`, already exists in `users`, or would be produced twice. When
adopting this for another deployment, pick a marker that cannot occur in a
real address.


Feature flags
-------------

Feature flags allows our apps (condenser mainly) to hide certain features behind flags.

Flags can be set individually for users or probabilistically to roll out a feature incrementally, for example `set_flag_probability orange_theme 0.5` will enable the flag for ~50% of our users. Changing the flag probability does not re-randomize the user selection so that a user that had their flag enabled at 0.5 will still have it enabled when going to 0.75. This is achieved by seeding a PRNG with the shasum of username+flag.

Flags set individually per user always takes precedence.

### API

#### `get_feature_flags <account>`

Get feature flags object for the username `<account>`.

*Authenticated: requires signature of `<account>` or an admin account.*

Returns: Key value mapping of feature flags, missing flags should be treated as `false` by the client.

```js
{
    horse_hockey_minigame_unlocked: true,
    donovan_theme: false
}
```


#### `get_feature_flag <account> <flag>`

Get specific `<flag>` for the username `<account>`.

*Authenticated: requires signature of <account> or an admin account.*

Returns: false/true


#### `set_feature_flag <account> <flag> <value>`

Set a `<flag>` override for the username `<account>`.

*Authenticated: requires signature of an admin account.*


#### `set_feature_flag_probability <flag> <probability>`

Set the `<probability>` expressed as a fraction `0.0` to `1.0` that a `<flag>` will resolve to true.

*Authenticated: requires signature of an admin account.*


#### `get_feature_flag_probabilities`

Get all the set flag probabilities.

*Authenticated: requires signature of an admin account.*

```js
{
    horse_hockey_minigame_unlocked: 1.0,
    donovan_theme: 0.5,
    lucky_af: 0.0001
}
```


User data
---------

Conveyor is the central point for storing sensitive user data (email, phone, etc). No other services should store this data and should instead query for it here every time.

### API

#### `get_user_data <account>`

Return user data for `<account>`, returns an error if the account is not found.

*Authenticated: requires signature of an admin account or the requested user.*

```js
{
    phone: '+1480080085',
    email: 'foo@bar.com'
}
```


#### `set_user_data <account> <data>`

Set user data for `<account>`.

*Authenticated: requires signature of an admin account.*

`<data>` is an object with the keys `email` and `phone`.


#### `is_email_registered <email>`

Check if the `<email>` address is in the database.

*Authenticated: requires signature of an admin account.*

Returns `true` or `false`


#### `is_phone_registered <phone>`

Check if the `<phone>` number is in the database.

*Authenticated: requires signature of an admin account.*

Returns `true` or `false`



User tags
---------

Tagging mechanism for other services, allows defining and assigning tags to accounts (or other identifiers) and querying for them.

### API

#### `define_tag <name> <description>`

Define a new tag, valid tag names include only alphanumeric characters and underscore (`_`), description is required.

*Authenticated: requires signature of an admin account.*


#### `list_tags`

List all defined tags.

*Authenticated: requires signature of an admin account.*

```js
[ { name: 'make_site_unbearable', description: 'Slows down the site for user by adding a sleep(5) to every request.' },
  { name: 'accepted_tos', description: 'User has accepted the terms of service' } ]
```

#### `assign_tag <uid> <tag> [memo]`

Assign `<tag>` to user, throws if tag is not defined.

Note that this is a no-op if user already has the tag.

*Authenticated: requires signature of an admin account.*


#### `unassign_tag <uid> <tag>`

Remove `<tag>` from user.

Note that this is a no-op if user already has the tag.

*Authenticated: requires signature of an admin account.*


#### `get_users_by_tags <tags>`

Get a list of users that has `<tags>` assigned, `<tags>` can be either
a string or an array of strings in which case the user must have all the tags given
to be included in the response.

*Authenticated: requires signature of an admin account.*

```js
[ 'some_user', 'another_user' ]
```


#### `get_tags_for_user <uid>`

Get a list of tags assigned to `<uid>`.

```js
[ 'some_tag', 'another_tag' ]
```

*Authenticated: requires signature of an admin account.*

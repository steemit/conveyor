-- Synthetic rows written the way Sequelize writes them: every column of the
-- model, camelCase timestamps included. None of this is real data.
INSERT INTO "tags" ("name", "description", "createdAt", "updatedAt") VALUES
  ('accepted_tos', 'Accepted TOS', '2018-06-14 00:00:00+00', '2018-06-14 00:00:00+00'),
  ('accepted_tos_20180614', 'Accepted TOS 2018-06-14', '2018-06-14 00:00:00+00', '2018-06-14 00:00:00+00');

INSERT INTO "users" ("account", "email", "phone", "createdAt", "updatedAt") VALUES
  ('legacy-alice', 'legacy-alice@example.com', '+15550000001', '2018-02-05 23:26:52+00', '2018-02-05 23:26:52+00'),
  ('legacy-bob', 'legacy-bob@example.com', NULL, '2019-01-01 00:00:00+00', '2019-01-01 00:00:00+00');

INSERT INTO "usertags" ("uid", "tag", "memo", "deletedAt", "createdAt", "updatedAt") VALUES
  ('legacy-alice', 'accepted_tos_20180614', 'Created by faucet from rehearsal', NULL, '2018-06-14 00:00:00+00', '2018-06-14 00:00:00+00'),
  ('legacy-alice', 'accepted_tos', 'legacy note', '2019-01-01 00:00:00+00', '2018-06-15 00:00:00+00', '2019-01-01 00:00:00+00');

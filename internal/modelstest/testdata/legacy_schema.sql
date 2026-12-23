-- Legacy schema, verbatim as emitted by Sequelize 4.27.0 sync() for the
-- TypeScript models in src/database.ts (legacy branch), captured against
-- PostgreSQL 15. This is the schema the Go version has to work with (#67).
CREATE TABLE IF NOT EXISTS "users" ("account" VARCHAR(255) , "email" VARCHAR(255) UNIQUE, "phone" VARCHAR(255) UNIQUE, "createdAt" TIMESTAMP WITH TIME ZONE NOT NULL, "updatedAt" TIMESTAMP WITH TIME ZONE NOT NULL, UNIQUE ("email"), UNIQUE ("phone"), PRIMARY KEY ("account"));
CREATE TABLE IF NOT EXISTS "tags" ("name" VARCHAR(255) , "description" VARCHAR(255) NOT NULL, "createdAt" TIMESTAMP WITH TIME ZONE NOT NULL, "updatedAt" TIMESTAMP WITH TIME ZONE NOT NULL, PRIMARY KEY ("name"));
CREATE TABLE IF NOT EXISTS "usertags" ("id"   SERIAL , "uid" VARCHAR(255) NOT NULL, "tag" VARCHAR(255) NOT NULL REFERENCES "tags" ("name"), "deletedAt" TIMESTAMP WITH TIME ZONE DEFAULT NULL, "memo" VARCHAR(255) NOT NULL, "createdAt" TIMESTAMP WITH TIME ZONE NOT NULL, "updatedAt" TIMESTAMP WITH TIME ZONE NOT NULL, PRIMARY KEY ("id"));
CREATE INDEX "usertags_uid" ON "usertags" ("uid");

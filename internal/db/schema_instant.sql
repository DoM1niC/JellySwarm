-- Eigene Tabellen dieses Servers. Das Original kennt sie nicht und lässt sie in Ruhe.
CREATE TABLE IF NOT EXISTS "InstantServers" (
    "Id" TEXT NOT NULL PRIMARY KEY,
    "Name" TEXT NOT NULL,
    "Url" TEXT NOT NULL,
    "PublicUrl" TEXT NOT NULL,
    "AccessToken" TEXT NOT NULL,
    "RemoteUserId" TEXT NOT NULL,
    "RemoteUserName" TEXT NOT NULL,
    "RemoteServerId" TEXT NOT NULL,
    "Version" TEXT NOT NULL,
    "Mode" TEXT NOT NULL,
    "IsEnabled" INTEGER NOT NULL,
    "IsInstant" INTEGER NOT NULL,
    "Libraries" TEXT NOT NULL,
    "DateCreated" TEXT NOT NULL,
    "DateLastSync" TEXT NULL,
    "LastError" TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS "InstantRemoteItems" (
    "ItemId" TEXT NOT NULL PRIMARY KEY,
    "ServerKey" TEXT NOT NULL,
    "RemoteKey" TEXT NOT NULL,
    "Etag" TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS "IX_InstantRemoteItems_ServerKey_RemoteKey" ON "InstantRemoteItems" ("ServerKey", "RemoteKey");
CREATE TABLE IF NOT EXISTS "InstantSettings" (
    "Key" TEXT NOT NULL PRIMARY KEY,
    "Value" TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS "InstantUsers" (
    "UserId" TEXT NOT NULL PRIMARY KEY,
    "DisplayName" TEXT NOT NULL,
    "IsManual" INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS "InstantKeys" (
    "Id" TEXT NOT NULL PRIMARY KEY,
    "Secret" TEXT NOT NULL,
    "Url" TEXT NOT NULL,
    "ForServer" TEXT NOT NULL,
    "MaxUses" INTEGER NOT NULL,
    "Uses" INTEGER NOT NULL,
    "IsGroup" INTEGER NOT NULL,
    "IsAllFolders" INTEGER NOT NULL,
    "Folders" TEXT NOT NULL,
    "DateCreated" TEXT NOT NULL,
    "DateExpires" TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS "InstantPeers" (
    "ServerId" TEXT NOT NULL PRIMARY KEY,
    "UserId" TEXT NOT NULL,
    "Name" TEXT NOT NULL,
    "IsGroup" INTEGER NOT NULL,
    "IsAllFolders" INTEGER NOT NULL,
    "Folders" TEXT NOT NULL,
    "DateCreated" TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS "InstantPlaybacks" (
    "Id" TEXT NOT NULL PRIMARY KEY,
    "UserId" TEXT NOT NULL,
    "ItemId" TEXT NOT NULL,
    "SeriesId" TEXT NOT NULL,
    "Kind" TEXT NOT NULL,
    "Name" TEXT NOT NULL,
    "SeriesName" TEXT NOT NULL,
    "Season" INTEGER NULL,
    "Episode" INTEGER NULL,
    "Client" TEXT NOT NULL,
    "Device" TEXT NOT NULL,
    "Method" TEXT NOT NULL,
    "Detail" TEXT NOT NULL,
    "DateStarted" TEXT NOT NULL,
    "DateEnded" TEXT NOT NULL,
    "PlaySeconds" INTEGER NOT NULL,
    "StartTicks" INTEGER NOT NULL,
    "PositionTicks" INTEGER NOT NULL,
    "RunTimeTicks" INTEGER NOT NULL,
    "IsCompleted" INTEGER NOT NULL,
    "Source" TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS "IX_InstantPlaybacks_DateStarted" ON "InstantPlaybacks" ("DateStarted");
CREATE INDEX IF NOT EXISTS "IX_InstantPlaybacks_ItemId_UserId" ON "InstantPlaybacks" ("ItemId", "UserId");
CREATE INDEX IF NOT EXISTS "IX_InstantPlaybacks_SeriesId" ON "InstantPlaybacks" ("SeriesId");
CREATE TABLE IF NOT EXISTS "InstantReports" (
    "Id" TEXT NOT NULL PRIMARY KEY,
    "UserId" TEXT NOT NULL,
    "ItemId" TEXT NOT NULL,
    "SeriesId" TEXT NOT NULL,
    "Kind" TEXT NOT NULL,
    "Name" TEXT NOT NULL,
    "SeriesName" TEXT NOT NULL,
    "Season" INTEGER NULL,
    "Episode" INTEGER NULL,
    "Reason" TEXT NOT NULL,
    "Text" TEXT NOT NULL,
    "PositionTicks" INTEGER NULL,
    "Client" TEXT NOT NULL,
    "Device" TEXT NOT NULL,
    "Detail" TEXT NOT NULL,
    "Status" TEXT NOT NULL,
    "Answer" TEXT NOT NULL,
    "HandledById" TEXT NOT NULL,
    "DateCreated" TEXT NOT NULL,
    "DateUpdated" TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS "IX_InstantReports_DateCreated" ON "InstantReports" ("DateCreated");
CREATE INDEX IF NOT EXISTS "IX_InstantReports_ItemId" ON "InstantReports" ("ItemId");

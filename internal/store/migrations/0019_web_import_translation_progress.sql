-- Translation progress of a book lives here, not in the server's memory: the
-- pages read it from one place, and a restart does not lose it. A null total
-- means it has not been counted yet.
alter table web_imports add column translation_total integer;
alter table web_imports add column translation_done integer not null default 0;
alter table web_imports add column translation_next integer not null default 0;
alter table web_imports add column translation_queued integer not null default 0;

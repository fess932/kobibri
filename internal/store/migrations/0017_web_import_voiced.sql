-- Voicing is off for a book until the owner switches it on; it then runs in the
-- translation loop whenever nothing is waiting to be translated.
alter table web_imports add column voiced integer not null default 0;

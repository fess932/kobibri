-- A paused import is neither checked for new chapters nor translated until it
-- is resumed. A step already under way finishes first.
alter table web_imports add column paused integer not null default 0;

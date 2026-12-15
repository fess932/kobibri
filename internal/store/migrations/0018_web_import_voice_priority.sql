-- Voicing a book takes a place in the same queue as translation: the video card
-- does the first entry with work. Zero means not queued yet; it then goes last.
alter table web_imports add column voice_priority integer not null default 0;

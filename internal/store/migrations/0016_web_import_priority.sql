-- The order the translation loop works through books in, lowest first. The
-- owner moves books up and down; a new import joins at the end.
alter table web_imports add column priority integer not null default 0;
update web_imports set priority = source_book_id;

-- +goose Up
ALTER TABLE google_accounts ADD COLUMN selected_calendars jsonb NOT NULL DEFAULT '[]'::jsonb;
UPDATE google_accounts SET selected_calendars =
  (CASE WHEN work_calendar_id <> '' THEN jsonb_build_array(jsonb_build_object('id', work_calendar_id, 'name', 'Работа', 'description', '')) ELSE '[]'::jsonb END) ||
  (CASE WHEN family_calendar_id <> '' AND family_calendar_id <> work_calendar_id THEN jsonb_build_array(jsonb_build_object('id', family_calendar_id, 'name', 'Семья', 'description', '')) ELSE '[]'::jsonb END);

-- +goose Down
ALTER TABLE google_accounts DROP COLUMN selected_calendars;

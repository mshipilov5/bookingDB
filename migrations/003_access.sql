ALTER TABLE users ADD COLUMN password_hash text;
CREATE TABLE sessions (
 token_hash text PRIMARY KEY,
 user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 expires_at timestamptz NOT NULL
);
CREATE INDEX sessions_expiry ON sessions(expires_at);

CREATE TABLE equipment (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 name text UNIQUE NOT NULL
);
CREATE TABLE room_equipment (
 room_id bigint REFERENCES rooms(id) ON DELETE CASCADE,
 equipment_id bigint REFERENCES equipment(id),
 quantity integer NOT NULL CHECK(quantity > 0),
 PRIMARY KEY(room_id,equipment_id)
);
INSERT INTO equipment(name) VALUES ('Проектор'),('Компьютер'),('Доска'),('Микрофон'),('Кондиционер');
INSERT INTO room_equipment
SELECT r.id,e.id,CASE WHEN e.name='Компьютер' THEN r.capacity ELSE 1 END
FROM rooms r CROSS JOIN equipment e
WHERE r.deleted_at IS NULL AND r.id <= 6 AND
(e.name='Доска' OR (r.number IN ('305','307','401') AND e.name='Проектор')
 OR (r.number IN ('305','214') AND e.name='Компьютер')
 OR (r.number='401' AND e.name IN ('Микрофон','Кондиционер')));

CREATE TABLE audit_logs (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 user_id bigint REFERENCES users(id) ON DELETE SET NULL,
 table_name text NOT NULL, action text NOT NULL,
 old_data jsonb, new_data jsonb, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE FUNCTION log_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE actor bigint := nullif(current_setting('booking.actor',true),'')::bigint;
BEGIN
 IF TG_TABLE_NAME='bookings' THEN
  actor := coalesce(NEW.user_id,OLD.user_id);
 END IF;
 INSERT INTO audit_logs(user_id,table_name,action,old_data,new_data)
 VALUES(actor,TG_TABLE_NAME,TG_OP,to_jsonb(OLD),to_jsonb(NEW));
 RETURN NULL;
END;
$$;
CREATE TRIGGER booking_log AFTER INSERT OR UPDATE OR DELETE ON bookings FOR EACH ROW EXECUTE FUNCTION log_change();
CREATE TRIGGER room_log AFTER INSERT OR UPDATE OR DELETE ON rooms FOR EACH ROW EXECUTE FUNCTION log_change();
CREATE TRIGGER equipment_log AFTER INSERT OR UPDATE OR DELETE ON room_equipment FOR EACH ROW EXECUTE FUNCTION log_change();

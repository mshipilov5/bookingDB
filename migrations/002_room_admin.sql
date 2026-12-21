ALTER TABLE users ADD COLUMN role text NOT NULL DEFAULT 'student'
    CHECK (role IN ('student', 'admin'));

INSERT INTO users (name, role) VALUES ('Администратор', 'admin');

ALTER TABLE rooms ADD COLUMN deleted_at timestamptz;
ALTER TABLE rooms DROP CONSTRAINT rooms_building_number_key;

CREATE UNIQUE INDEX rooms_active_building_number ON rooms (building, number)
    WHERE deleted_at IS NULL;

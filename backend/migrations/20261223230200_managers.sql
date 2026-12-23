-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE manager_operations (
    actor_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    key_hash BINARY(32) NOT NULL,
    fingerprint BINARY(32) NOT NULL,
    response JSON NOT NULL,
    PRIMARY KEY (actor_id, key_hash),
    FOREIGN KEY (actor_id) REFERENCES accounts(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE manager_audit (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    actor_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    manager_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NULL,
    action ENUM('create','permissions','remove') NOT NULL,
    result ENUM('ok','forbidden','revision_conflict','key_conflict') NOT NULL,
    permissions JSON NULL,
    created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    KEY manager_history (manager_id, id),
    FOREIGN KEY (actor_id) REFERENCES accounts(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- Для незакрытого обращения NULL в manager_id означает общую очередь.
CREATE TABLE manager_case_assignments (
    case_id VARBINARY(255) PRIMARY KEY,
    manager_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NULL,
    closed_at DATETIME(6) NULL,
    KEY assigned_cases (manager_id, closed_at),
    FOREIGN KEY (manager_id) REFERENCES accounts(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
-- Только для одноразовой базы. Удаляются история изменений и назначения обращений.
DROP TABLE manager_case_assignments;
DROP TABLE manager_audit;
DROP TABLE manager_operations;

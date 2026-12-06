package datascope

import (
	"context"
	"database/sql"
	"errors"
	"math"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrPersonalOwnerUnverified          = errors.New("当前账号的租户及主部门归属未验证")
	ErrPersonalWriteTransactionRequired = errors.New("个人写入范围需要现有 PostgreSQL 事务")
	ErrInvalidPersonalScope             = errors.New("个人数据范围无效或不属于当前事务")
)

// PersonalScope is a transaction-bound self scope, not a role or department
// visibility grant. Its fields cannot be populated from a request. Never cache
// it or retain it after rolling back to a savepoint preceding resolution.
// Business-table schema validation remains the caller's responsibility. The
// organization schema must retain its primary keys and the unique primary
// membership index; row locks alone cannot exclude a second primary insertion.
type PersonalScope struct {
	userID              uint
	tenantID            int64
	primaryDepartmentID int64
	tx                  *sql.Tx
}

func (s PersonalScope) UserID() uint               { return s.userID }
func (s PersonalScope) TenantID() int64            { return s.tenantID }
func (s PersonalScope) PrimaryDepartmentID() int64 { return s.primaryDepartmentID }

// Restrict adds conjunctive ownership predicates to an ORM query for a table
// with user_id and tenant_id. Model soft deletion and other domain predicates
// remain in the supplied query. Use conjunctions only; this is not an authority
// for arbitrary Or, Raw SQL, association loading, or writes to ownership fields.
// A rejected scope returns no query. Finishing a query after its transaction
// ends fails in database/sql, even if Restrict itself succeeds.
func (s PersonalScope) Restrict(db *gorm.DB) (*gorm.DB, error) {
	if s.userID == 0 || s.tenantID <= 0 || s.primaryDepartmentID <= 0 || s.tx == nil || personalSQLTx(db) != s.tx {
		return nil, ErrInvalidPersonalScope
	}
	return db.Session(&gorm.Session{QueryFields: true}).Where(clause.And(
		clause.Eq{Column: clause.Column{Table: clause.CurrentTable, Name: "tenant_id"}, Value: s.tenantID},
		clause.Eq{Column: clause.Column{Table: clause.CurrentTable, Name: "user_id"}, Value: s.userID},
	)), nil
}

// ResolvePersonalWrite verifies the current actor and primary membership inside
// an existing PostgreSQL transaction. Row locks remain held until the caller
// commits or rolls back. It neither starts/commits a transaction nor migrates,
// assigns, or caches ownership; no role can widen this personal scope.
func ResolvePersonalWrite(ctx context.Context, db *gorm.DB, userID uint) (PersonalScope, error) {
	if userID == 0 || uint64(userID) > math.MaxInt64 {
		return PersonalScope{}, ErrPersonalOwnerUnverified
	}
	tx := personalSQLTx(db)
	if tx == nil || db.Dialector == nil || db.Dialector.Name() != "postgres" {
		return PersonalScope{}, ErrPersonalWriteTransactionRequired
	}
	if db.Error != nil {
		return PersonalScope{}, db.Error
	}
	var origin bool
	if err := tx.QueryRowContext(ctx, `SELECT current_setting('session_replication_role') = 'origin'`).Scan(&origin); err != nil {
		return PersonalScope{}, err
	}
	if !origin {
		return PersonalScope{}, ErrPersonalOwnerUnverified
	}
	for _, query := range []string{
		`SET LOCAL lock_timeout = '3s'`,
		`SET LOCAL row_security = off`,
		`LOCK TABLE sys_tenants, sys_departments, sys_users, sys_user_departments IN ACCESS SHARE MODE`,
	} {
		if _, err := tx.ExecContext(ctx, query); err != nil {
			return PersonalScope{}, err
		}
	}
	var tenantID, departmentID int64
	err := tx.QueryRowContext(ctx, `SELECT u.tenant_id, u.primary_department_id
		FROM sys_users u
		JOIN sys_tenants t ON t.id = u.tenant_id
		JOIN sys_departments d ON d.id = u.primary_department_id AND d.tenant_id = u.tenant_id
		JOIN sys_user_departments m ON m.user_id = u.id AND m.tenant_id = u.tenant_id
			AND m.department_id = u.primary_department_id AND m.is_primary
		WHERE u.id = $1 AND u.deleted_at IS NULL AND u.enable = 1
			AND u.tenant_id > 0 AND u.primary_department_id > 0
			AND t.status = 'active' AND d.status = 'active'
			AND (SELECT count(*) FROM sys_user_departments p WHERE p.user_id = u.id AND p.is_primary) = 1
		FOR SHARE OF u, t, d, m`, userID).Scan(&tenantID, &departmentID)
	if errors.Is(err, sql.ErrNoRows) {
		return PersonalScope{}, ErrPersonalOwnerUnverified
	}
	if err != nil {
		return PersonalScope{}, err
	}
	if tenantID <= 0 || departmentID <= 0 {
		return PersonalScope{}, ErrPersonalOwnerUnverified
	}
	return PersonalScope{userID: userID, tenantID: tenantID, primaryDepartmentID: departmentID, tx: tx}, nil
}

// Prepared sessions may create different wrappers around the same transaction.
// Neither a wrapper pointer nor a PostgreSQL backend PID identifies its lifetime.
func personalSQLTx(db *gorm.DB) *sql.Tx {
	if db == nil || db.Statement == nil {
		return nil
	}
	var pool gorm.ConnPool = db.Statement.ConnPool
	for {
		switch conn := pool.(type) {
		case *sql.Tx:
			return conn
		case *gorm.PreparedStmtTX:
			if conn == nil {
				return nil
			}
			pool = conn.Tx
		default:
			return nil
		}
	}
}

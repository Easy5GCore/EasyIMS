package backup

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const sampleDump = `-- MariaDB dump 10.19  Distrib 10.11.6-MariaDB, for debian-linux-gnu (x86_64)
/*M!999999\- enable the sandbox mode */
/*!40101 SET @OLD_CHARACTER_SET_CLIENT=@@CHARACTER_SET_CLIENT */;
DROP DATABASE IF EXISTS ` + "`app`" + `;
CREATE DATABASE /*!32312 IF NOT EXISTS*/ ` + "`app`" + ` /*!40100 DEFAULT CHARACTER SET utf8mb4 */;
USE ` + "`app`" + `;
DROP TABLE IF EXISTS ` + "`people`" + `;
CREATE TABLE ` + "`people`" + ` (
  ` + "`id`" + ` bigint(20) unsigned NOT NULL AUTO_INCREMENT,
  ` + "`name`" + ` varchar(64) NOT NULL,
  ` + "`note`" + ` text DEFAULT NULL,
  ` + "`blob`" + ` blob DEFAULT NULL,
  PRIMARY KEY (` + "`id`" + `),
  KEY ` + "`ix`" + ` (` + "`name`" + `(10))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
LOCK TABLES ` + "`people`" + ` WRITE;
/*!40000 ALTER TABLE ` + "`people`" + ` DISABLE KEYS */;
INSERT INTO ` + "`people`" + ` VALUES (1,'Al\'s ''quoted'' \\ back','line1\nline2\r\n\0end',0x4142),(2,'plain',NULL,''),(3,'it''s, (tricky); ok',_binary 'x\Zy',0x),(-4,'ü ünï','',X'ff00');
/*!40000 ALTER TABLE ` + "`people`" + ` ENABLE KEYS */;
UNLOCK TABLES;
DELIMITER ;;
CREATE TRIGGER t BEFORE UPDATE ON ` + "`people`" + ` FOR EACH ROW BEGIN
  INSERT INTO ` + "`people`" + ` VALUES (99,'must not be read',NULL,NULL);
END ;;
DELIMITER ;
INSERT INTO ` + "`people`" + ` (` + "`id`" + `,` + "`name`" + `) VALUES (5,'cols');
`

func TestParseDump(t *testing.T) {
	type row struct {
		cols []string
		vals []cell
	}
	var tables []*tableDef
	var rows []row
	err := parseDump(strings.NewReader(sampleDump), dumpHandler{
		Table: func(td *tableDef) error { tables = append(tables, td); return nil },
		Row: func(td *tableDef, cols []string, r []cell) error {
			if td.Name != "people" {
				t.Fatalf("table %s", td.Name)
			}
			rows = append(rows, row{cols, r})
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 1 || strings.Join(tables[0].Cols, ",") != "id,name,note,blob" || strings.Join(tables[0].PK, ",") != "id" {
		t.Fatalf("tables %+v", tables[0])
	}
	if len(rows) != 5 {
		t.Fatalf("rows %d", len(rows))
	}
	want := func(r, c int, kind cellKind, s string) {
		t.Helper()
		if got := rows[r].vals[c]; got.Kind != kind || got.S != s {
			t.Fatalf("row %d col %d = %+v, want kind %d %q", r, c, got, kind, s)
		}
	}
	want(0, 0, cellNumber, "1")
	want(0, 1, cellString, `Al's 'quoted' \ back`)
	want(0, 2, cellString, "line1\nline2\r\n\x00end")
	want(0, 3, cellHex, "AB")
	want(1, 2, cellNull, "")
	want(1, 3, cellString, "")
	want(2, 1, cellString, "it's, (tricky); ok")
	want(2, 2, cellString, "x\x1ay")
	want(2, 3, cellHex, "")
	want(3, 0, cellNumber, "-4")
	want(3, 1, cellString, "ü ünï")
	want(3, 3, cellHex, "\xff\x00")
	if strings.Join(rows[4].cols, ",") != "id,name" || len(rows[4].vals) != 2 {
		t.Fatalf("column list %+v", rows[4])
	}
}

func TestParseDumpMultiLineAndErrors(t *testing.T) {
	// A string with a raw newline (not what mariadb-dump writes, but legal).
	var got []string
	dump := "CREATE TABLE `t` (\n  `a` int,\n  `b` text\n) ENGINE=InnoDB;\nINSERT INTO `t` VALUES (1,'one\ntwo'),\n(2,'x');\n"
	err := parseDump(strings.NewReader(dump), dumpHandler{Row: func(_ *tableDef, _ []string, r []cell) error {
		got = append(got, r[1].S)
		return nil
	}})
	if err != nil || len(got) != 2 || got[0] != "one\ntwo" || got[1] != "x" {
		t.Fatalf("got %q err %v", got, err)
	}
	for _, bad := range []string{
		"CREATE TABLE `t` (\n `a` int\n);\nINSERT INTO `t` VALUES (1,2;\n",
		"CREATE TABLE `t` (\n `a` int\n);\nINSERT INTO `t` VALUES (1,wat);\n",
		"CREATE TABLE `t` (\n `a` int\n);\nINSERT INTO `t` VALUES (1,2);",
		"CREATE TABLE `t` (\n `a` int\n);\nINSERT INTO `t` VALUES (1,'open",
	} {
		err := parseDump(strings.NewReader(bad), dumpHandler{})
		if strings.Contains(bad, "(1,2);") {
			if err == nil {
				t.Fatalf("a row with 1 column list of 1 and 2 values should fail")
			}
			continue
		}
		if err == nil {
			t.Fatalf("%q: no error", bad)
		}
	}
	// Non-SQL text (the test fake's dumps) is skipped, not an error.
	if err := parseDump(strings.NewReader("DB x\nusers v1\nSCHEMA-ONLY a,b\n"), dumpHandler{}); err != nil {
		t.Fatal(err)
	}
}

func TestParseDumpKeyAndNumbers(t *testing.T) {
	dump := "CREATE TABLE `m` (\n  `a` int,\n  `b` varchar(5),\n  `c` double,\n  PRIMARY KEY (`a`,`b`)\n);\nINSERT INTO `m` VALUES (1,'x',1.5e3),(2,'y',-0.25);\n"
	var td *tableDef
	var cs []cell
	err := parseDump(strings.NewReader(dump), dumpHandler{Row: func(t *tableDef, _ []string, r []cell) error {
		td = t
		cs = append(cs, r[2])
		return nil
	}})
	if err != nil || strings.Join(td.PK, ",") != "a,b" || cs[0].S != "1.5e3" || cs[1].S != "-0.25" {
		t.Fatalf("%+v %+v %v", td, cs, err)
	}
}

// mariadb-dump 11.x writes one row per line. A large table must parse in linear time (it was parsed again at every
// line), and a ';' or quote inside a value must not end the statement.
func TestParseDumpOneRowPerLineIsLinear(t *testing.T) {
	var b strings.Builder
	b.WriteString("CREATE TABLE `t` (\n  `id` int(11) NOT NULL,\n  `s` text,\n  PRIMARY KEY (`id`)\n) ENGINE=InnoDB;\n")
	const statements, perStmt = 20, 5000
	for s := 0; s < statements; s++ {
		b.WriteString("INSERT INTO `t` VALUES\n")
		for r := 0; r < perStmt; r++ {
			sep := ",\n"
			if r == perStmt-1 {
				sep = ";\n"
			}
			fmt.Fprintf(&b, "(%d,'row; it\\'s \"%d\"),(0,\\'x\\');')%s", s*perStmt+r, r, sep)
		}
	}
	start := time.Now()
	n := 0
	err := parseDump(strings.NewReader(b.String()), dumpHandler{Row: func(_ *tableDef, _ []string, r []cell) error {
		if n == 1 && r[1].S != `row; it's "1"),(0,'x');` {
			t.Errorf("value = %q", r[1].S)
		}
		n++
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if n != statements*perStmt {
		t.Fatalf("rows = %d, want %d", n, statements*perStmt)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("parsing %d rows took %s", n, d)
	}
}

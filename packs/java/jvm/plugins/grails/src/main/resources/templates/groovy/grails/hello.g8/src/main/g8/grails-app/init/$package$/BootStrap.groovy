package $package$

import grails.util.Environment

class BootStrap {

    def grailsApplication

    def init = { servletContext ->
        String database = grailsApplication.config.getProperty('dataSource.url', String, '')
        if (Environment.current == Environment.PRODUCTION && database.startsWith('jdbc:h2:mem:')) {
            log.warn('The data is in memory and is lost when the application stops: set JDBC_URL to keep it.')
        }
        // Hibernate 7 requires an active transaction for writes.
        Note.withTransaction {
            if (Note.count() == 0) {
                new Note(title: 'hello', body: 'from jk').save(flush: true)
            }
        }
    }

    def destroy = {
    }
}
